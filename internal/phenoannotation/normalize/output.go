package normalize

import (
	"bytes"
	"encoding/csv"
	"os"

	E "github.com/IBM/fp-go/v2/either"
	FILE "github.com/IBM/fp-go/v2/file"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
)

const (
	filePerm os.FileMode = 0o600
	dirPerm  os.FileMode = 0o755
)

// encodeCSV encodes rows as CSV bytes. WriteAll flushes and returns the
// flush error.
func encodeCSV(rows [][]string) E.Either[error, []byte] {
	var buf bytes.Buffer
	err := csv.NewWriter(&buf).WriteAll(rows)
	return E.TryCatchError(buf.Bytes(), err)
}

// writeCSV encodes records as CSV and writes them to path, overwriting any
// existing file.
func writeCSV(path string, records []Record) IOE.IOEither[error, []byte] {
	return F.Pipe4(
		records,
		IOE.Of[error, []Record],
		IOE.Map[error](recordRows),
		IOE.ChainEitherK(encodeCSV),
		IOE.Chain(IOEF.WriteFile(path, filePerm)),
	)
}

// Publish checks the context, creates the destination folder when it is
// missing, and writes phenotype.csv and new-strain.csv into it.
func Publish(s State) IOE.IOEither[error, State] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.ChainFirst(F.Flow2(stateOut.Get, F.Bind2nd(IOEF.MkdirAll, dirPerm))),
		IOE.ChainFirst(F.Flow2(
			stateExisting.Get,
			F.Bind1st(writeCSV, F.Pipe2(s, stateOut.Get, FILE.Join("phenotype.csv"))),
		)),
		IOE.ChainFirst(F.Flow2(
			stateNew.Get,
			F.Bind1st(writeCSV, F.Pipe2(s, stateOut.Get, FILE.Join("new-strain.csv"))),
		)),
	)
}
