# Check CSV rows in one SQL query

A subcommand loads its CSV input into SQLite with `filesql` and checks all the rows in one SQL query.
The query writes a `row_error` value for each bad row.
The subcommand stops before the first service request when one or more rows are bad.
We use SQL because one query can check rules across rows, for example two curators for one descriptor.

## Considered Options

- **We considered a loop over the rows in Go.** We did not use this option because rules across rows need extra maps and extra passes in Go.
