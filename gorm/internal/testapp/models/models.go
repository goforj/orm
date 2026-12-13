// Package models contains the application's monitoring records and relationships.
package models

//go:generate go run -C ../../../../cmd/ormgen . -dir $PWD -model Monitor=monitors -model Check=monitor_checks -model Profile=monitor_profiles -model Tag=tags -model MonitorTag=monitor_tags -model Note=notes -column Check.MonitorID=probe_ref
