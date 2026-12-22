package phenotype

import (
	"fmt"
	"path"
	"time"

	"github.com/IBM/fp-go/v2/clock"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	S "github.com/IBM/fp-go/v2/string"
)

const logTimeLayout = "20060102-150405"

var (
	hasLogFilePath = F.Flow2(stateL.LogFilePath.Get, S.IsNonEmpty)
	needsLogUpload = F.Pipe1(hasStore, P.And(hasLogFilePath))
)

// logKey is <log-file-bucket-path>/<batch>/<command>-<batch>-<UTC time>.log.
func (s State) logKey(now time.Time) string {
	return path.Join(
		stateLogPath.Get(s),
		stateBatch.Get(s),
		fmt.Sprintf(
			"%s-%s-%s.log",
			stateCommand.Get(s), stateBatch.Get(s), now.UTC().Format(logTimeLayout),
		),
	)
}

func uploadLogError(object string, err error) error {
	return fmt.Errorf(
		"the run finished and its data was created, only the log upload to %s failed, "+
			"do not run this batch again: %w",
		object, err,
	)
}

func (s State) putLog() IOE.IOEither[error, struct{}] {
	key := F.Pipe3(s, stateL.Context.Get, clock.Now, s.logKey)
	bucket := stateS3Bucket.Get(s)
	return F.Pipe1(
		stateL.Store.Get(s).PutFile(
			stateL.Context.Get(s),
			bucket,
			key,
			stateL.LogFilePath.Get(s),
		),
		IOE.MapLeft[struct{}](F.Bind1st(uploadLogError, bucket+"/"+key)),
	)
}

// UploadLog uploads the log file of a successful bucket run to S3/MinIO.
func (s State) UploadLog() IOE.IOEither[error, struct{}] {
	return F.Pipe1(
		s,
		F.Pipe1(
			needsLogUpload,
			P.Fold(
				F.Constant1[State](IOE.Of[error](struct{}{})),
				State.putLog,
			),
		),
	)
}
