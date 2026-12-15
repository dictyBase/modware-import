package strain

import (
	F "github.com/IBM/fp-go/v2/function"
	L "github.com/IBM/fp-go/v2/optics/lens"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
)

// Generated lenses for each record, and composed lenses from State.
var (
	recordL  = phenotype.MakeRecordLenses()
	specL    = MakeSpecLenses()
	createdL = MakeCreatedLenses()
	optionsL = MakeOptionsLenses()
	stateL   = MakeStateLenses()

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
	scannedRowLineNum = L.MakeLens(
		func(r scannedRow) int { return r.LineNum },
		func(r scannedRow, v int) scannedRow { r.LineNum = v; return r },
	)
	scannedRowAssignedBy = F.Pipe1(scannedRowRecord, L.Compose[scannedRow](recordL.AssignedBy))
)
