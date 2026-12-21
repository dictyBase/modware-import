package strain

import (
	F "github.com/IBM/fp-go/v2/function"
	L "github.com/IBM/fp-go/v2/optics/lens"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
)

// Generated lenses for each record, and composed lenses from State.
var (
	recordL       = phenotype.MakeRecordLenses()
	phenoL        = phenotype.MakeStateLenses()
	phenoOptionsL = phenotype.MakeOptionsLenses()
	createdL      = MakeCreatedLenses()
	optionsL      = MakeOptionsLenses()
	statsL        = MakeStatsLenses()
	stateL        = MakeStateLenses()

	// StatePhenotype focuses on the embedded phenotype.State of State. It holds
	// the context, the shared options, and the resources of one run.
	StatePhenotype = L.MakeLens(
		func(s State) phenotype.State { return s.State },
		func(s State, v phenotype.State) State { s.State = v; return s },
	)

	// StateContext focuses on the embedded context.Context of State.
	StateContext = F.Pipe1(StatePhenotype, L.Compose[State](phenoL.Context))
	// StateLogger focuses on the embedded *slog.Logger of State.
	StateLogger = F.Pipe1(StatePhenotype, L.Compose[State](phenoL.Logger))
	// StateTotalStrains focuses on Stats.TotalStrains of State.
	StateTotalStrains = F.Pipe1(stateL.Stats, L.Compose[State](statsL.TotalStrains))
	// StateTotalPhenotypes focuses on Stats.TotalPhenotypes of State.
	StateTotalPhenotypes = F.Pipe1(stateL.Stats, L.Compose[State](statsL.TotalPhenotypes))
	// StateCreatedStrains focuses on Stats.CreatedStrains of State.
	StateCreatedStrains = F.Pipe1(stateL.Stats, L.Compose[State](statsL.CreatedStrains))
	// StateCreatedPhenotypes focuses on Stats.CreatedPhenotypes of State.
	StateCreatedPhenotypes = F.Pipe1(stateL.Stats, L.Compose[State](statsL.CreatedPhenotypes))
	// StateSkippedPhenotypes focuses on Stats.SkippedPhenotypes of State.
	StateSkippedPhenotypes = F.Pipe1(stateL.Stats, L.Compose[State](statsL.SkippedPhenotypes))
	stateStock             = F.Pipe1(StatePhenotype, L.Compose[State](phenoL.Stock))
	stateInputStream       = F.Pipe1(StatePhenotype, L.Compose[State](phenoL.Input))
	stateOptions           = F.Pipe1(StatePhenotype, L.Compose[State](phenoL.Options))
	stateInput             = F.Pipe1(stateOptions, L.Compose[State](phenoOptionsL.Input))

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
