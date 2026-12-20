package orm

import (
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
)

// ErrTxBusy reports an overlapping operation on the same transaction handle.
// Use the handle passed to the innermost callback and finish its work before returning.
var ErrTxBusy = errors.New("orm: transaction handle already in use")

// txScope follows copies of a transaction handle. A child gets a fresh scope
// while its parent stays reserved through savepoint cleanup.
type txScope struct {
	state    atomic.Uint32
	borrowed *sql.Tx
}

// activeBindings coordinates independent BindTx calls only while the borrowed
// transaction is in use. The caller owns its lifetime.
var activeBindings sync.Map

const (
	txIdle uint32 = iota
	txBusy
	txClosed
	txFailed
)

// enter reserves the handle without waiting on a callback that may itself be waiting on us.
func (s *txScope) enter() error {
	if s.state.CompareAndSwap(txIdle, txBusy) {
		if s.borrowed != nil {
			if _, busy := activeBindings.LoadOrStore(s.borrowed, s); busy {
				s.state.Store(txIdle)
				return ErrTxBusy
			}
		}
		return nil
	}
	switch s.state.Load() {
	case txClosed:
		return sql.ErrTxDone
	default:
		return ErrTxBusy
	}
}

// leave cannot reopen a callback that returned while its child was still running.
func (s *txScope) leave() {
	if s.borrowed != nil {
		activeBindings.Delete(s.borrowed)
	}
	s.state.CompareAndSwap(txBusy, txIdle)
}

// scoped gives callbacks their own handle and prevents a commit with unfinished work.
func (d DB) scoped(fn func(DB) error) (err error) {
	parent := d.scope
	d.scope = new(txScope)
	defer func() {
		if d.scope.state.Swap(txClosed) != txIdle {
			if parent != nil {
				parent.state.CompareAndSwap(txBusy, txFailed)
			}
			err = errors.Join(err, ErrTxBusy)
		}
	}()
	return fn(d)
}
