package phenotype

import (
	F "github.com/IBM/fp-go/v2/function"
	L "github.com/IBM/fp-go/v2/optics/lens"
)

// Generated lenses for each record, and composed lenses from State.
var (
	recordL    = MakeRecordLenses()
	optionsL   = MakeOptionsLenses()
	statsL     = MakeStatsLenses()
	connsL     = MakeConnectionsLenses()
	resourcesL = MakeResourcesLenses()
	stateL     = MakeStateLenses()

	// StateTotalPhenotypes focuses on Stats.TotalPhenotypes of State.
	StateTotalPhenotypes = F.Pipe1(stateL.Stats, L.Compose[State](statsL.TotalPhenotypes))
	// StateCreatedPhenotypes focuses on Stats.CreatedPhenotypes of State.
	StateCreatedPhenotypes = F.Pipe1(stateL.Stats, L.Compose[State](statsL.CreatedPhenotypes))

	stateInput       = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Input))
	stateInputSource = F.Pipe1(stateL.Options, L.Compose[State](optionsL.InputSource))
	stateStockHost   = F.Pipe1(stateL.Options, L.Compose[State](optionsL.StockHost))
	stateStockPort   = F.Pipe1(stateL.Options, L.Compose[State](optionsL.StockPort))
	stateAnnoHost    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AnnoHost))
	stateAnnoPort    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AnnoPort))

	scannedRowRecord = L.MakeLens(
		func(r scannedRow) Record { return r.Record },
		func(r scannedRow, v Record) scannedRow { r.Record = v; return r },
	)
	scannedRowError = L.MakeLens(
		func(r scannedRow) string { return r.RowError },
		func(r scannedRow, v string) scannedRow { r.RowError = v; return r },
	)
	scannedRowAssignedBy = F.Pipe1(scannedRowRecord, L.Compose[scannedRow](recordL.AssignedBy))
)
