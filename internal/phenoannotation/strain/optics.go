package strain

import (
	F "github.com/IBM/fp-go/v2/function"
	L "github.com/IBM/fp-go/v2/optics/lens"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
)

// Generated lenses for each record, and composed lenses from State.
var (
	recordL    = phenotype.MakeRecordLenses()
	phenoL     = phenotype.MakeStateLenses()
	createdL   = MakeCreatedLenses()
	optionsL   = MakeOptionsLenses()
	statsL     = MakeStatsLenses()
	connsL     = MakeConnectionsLenses()
	resourcesL = MakeResourcesLenses()
	stateL     = MakeStateLenses()

	phenoStateL = L.MakeLens(
		func(s State) phenotype.State { return s.State },
		func(s State, v phenotype.State) State { s.State = v; return s },
	)

	// StateContext focuses on the embedded context.Context of State.
	StateContext = F.Pipe1(phenoStateL, L.Compose[State](phenoL.Context))
	// StateStore focuses on the embedded ObjectStore of State.
	StateStore = F.Pipe1(phenoStateL, L.Compose[State](phenoL.Store))
	// StateLogger focuses on the embedded *slog.Logger of State.
	StateLogger = F.Pipe1(phenoStateL, L.Compose[State](phenoL.Logger))
	// StateTotalStrains focuses on Stats.TotalStrains of State.
	StateTotalStrains = F.Pipe1(stateL.Stats, L.Compose[State](statsL.TotalStrains))
	// StateTotalPhenotypes focuses on Stats.TotalPhenotypes of State.
	StateTotalPhenotypes = F.Pipe1(stateL.Stats, L.Compose[State](statsL.TotalPhenotypes))
	// StateCreatedStrains focuses on Stats.CreatedStrains of State.
	StateCreatedStrains = F.Pipe1(stateL.Stats, L.Compose[State](statsL.CreatedStrains))
	// StateCreatedPhenotypes focuses on Stats.CreatedPhenotypes of State.
	StateCreatedPhenotypes = F.Pipe1(stateL.Stats, L.Compose[State](statsL.CreatedPhenotypes))
	stateStock             = F.Pipe1(phenoStateL, L.Compose[State](phenoL.Stock))
	stateAnno              = F.Pipe1(phenoStateL, L.Compose[State](phenoL.Anno))

	stateInput        = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Input))
	stateInputSource  = F.Pipe1(stateL.Options, L.Compose[State](optionsL.InputSource))
	stateS3Bucket     = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3Bucket))
	stateS3BucketPath = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3BucketPath))
	stateBatch        = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Batch))
	stateS3Server     = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3Server))
	stateS3Port       = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3ServerPort))
	stateAccessKey    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AccessKey))
	stateSecretKey    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.SecretKey))
	stateAnnoHost     = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AnnoHost))
	stateAnnoPort     = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AnnoPort))
	stateHost         = F.Pipe1(stateL.Options, L.Compose[State](optionsL.StockHost))
	statePort         = F.Pipe1(stateL.Options, L.Compose[State](optionsL.StockPort))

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
