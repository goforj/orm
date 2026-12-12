module github.com/goforj/orm/native/plugins/dberrors

go 1.25.0

require (
	github.com/go-sql-driver/mysql v1.10.2
	github.com/goforj/orm/native v0.0.0
)

require filippo.io/edwards25519 v1.2.0 // indirect

replace github.com/goforj/orm/native => ../..
