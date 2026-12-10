package phenotype

import (
	F "github.com/IBM/fp-go/v2/function"
	L "github.com/IBM/fp-go/v2/optics/lens"
)

// Generated lenses for each record, and composed lenses from State.
var (
	recordL     = MakeRecordLenses()
	phenoKeyL   = MakePhenoKeyLenses()
	existingL   = MakeExistingLenses()
	plannedL    = MakePlannedLenses()
	planAccL    = MakeplanAccLenses()
	rowAttemptL = MakerowAttemptLenses()
	summaryL    = MakeSummaryLenses()
	optionsL    = MakeOptionsLenses()
	stateL      = MakeStateLenses()

	statePhenotypeInput = F.Pipe1(stateL.Options, L.Compose[State](optionsL.PhenotypeInput))
	stateCreatedInput   = F.Pipe1(stateL.Options, L.Compose[State](optionsL.CreatedInput))
	stateOut            = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Out))
	stateInputSource    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.InputSource))
	stateS3Bucket       = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3Bucket))
	stateS3BucketPath   = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3BucketPath))
	stateBatch          = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Batch))
	stateS3OutPath      = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3OutPath))
	stateS3Server       = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3Server))
	stateS3Port         = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3ServerPort))
	stateAccessKey      = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AccessKey))
	stateSecretKey      = F.Pipe1(stateL.Options, L.Compose[State](optionsL.SecretKey))
	stateStockHost      = F.Pipe1(stateL.Options, L.Compose[State](optionsL.StockHost))
	stateStockPort      = F.Pipe1(stateL.Options, L.Compose[State](optionsL.StockPort))
	stateAnnoHost       = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AnnoHost))
	stateAnnoPort       = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AnnoPort))
	stateDryRun         = F.Pipe1(stateL.Options, L.Compose[State](optionsL.DryRun))
)
