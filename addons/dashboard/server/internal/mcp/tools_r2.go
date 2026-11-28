package mcp

// The R2 tools (data; the app's db grant): spec 5.3, over the studio's agent mode (db.go)

const descDB = " The db grant means every row of this database can reach the model provider; redaction does not change that." +
	" A cell is masked whole when its column's name says it holds a secret (an alias defeats that)."

func r2Tools() []*Tool {
	return []*Tool{
		{Name: "db_schema", Title: "Database schema", Grant: gDB, AppArg: true, NoPreview: true, ReadOnly: true, Budget: 6000,
			Desc: "The app's own tables and views (schema, name, kind, rows estimate, size); with table: its columns " +
				"(name, type, nullable, default) and indexes. It counts against limit.db_per_minute (10 a minute per app, " +
				"with db_query)." + descUntrusted,
			Args: dbSchemaArgs{}, Data: dbSchemaData{}, Run: runDBSchema},
		{Name: "db_query", Title: "Query the database", Grant: gDB, AppArg: true, NoPreview: true, ReadOnly: true, Budget: 8000,
			Desc: "One read-only SQL statement on the app's PostgreSQL database as the app's role, in a transaction that " +
				"is rolled back: max_rows (50, at most 200), cells cut at cell_chars (200, at most 4,000), 16 KB of SQL, " +
				"the studio's statement clock (10 s in agent mode), 10 a minute per app with db_schema, one at a time per app; " +
				"page with LIMIT and OFFSET. Writes, other apps' and system " +
				"tables, the app's own functions, db_deny tables and extensions that reach the network are refused. " +
				"The app's functions run whatever they do inside, so they are refused; tables copied from a denied one " +
				"are not covered." + descDB + descUntrusted,
			Args: dbQueryArgs{}, Data: dbQueryData{}, Run: runDBQuery},
	}
}
