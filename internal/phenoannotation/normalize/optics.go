package normalize

import (
	F "github.com/IBM/fp-go/v2/function"
	L "github.com/IBM/fp-go/v2/optics/lens"
)

// Generated lenses for each record, and composed lenses that reach a
// nested field from the record that the pipeline carries.
var (
	recordL  = MakeRecordLenses()
	batchL   = MakeBatchLenses()
	optionsL = MakeOptionsLenses()
	stateL   = MakeStateLenses()
	requestL = MakesheetRequestLenses()

	// State to options.
	stateFolder = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Folder))
	stateSheet  = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Sheet))
	stateOut    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Out))

	// State to batch.
	stateExisting = F.Pipe1(stateL.Batch, L.Compose[State](batchL.Existing))
	stateNew      = F.Pipe1(stateL.Batch, L.Compose[State](batchL.New))
)
