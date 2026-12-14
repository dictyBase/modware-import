package strain

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/mail"
	"strings"

	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	EQ "github.com/IBM/fp-go/v2/eq"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
)

const csvFirstDataRow = 2

var (
	nonblank   = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	validEmail = F.Flow2(
		E.Eitherize1(mail.ParseAddress),
		E.IsRight[error, *mail.Address],
	)
	liveState = E.FromError(contextError)

	requiredOptions = F.Pipe6(
		F.Flow2(stateInput.Get, nonblank),
		P.And(F.Flow2(stateAnnoHost.Get, nonblank)),
		P.And(F.Flow2(stateAnnoPort.Get, nonblank)),
		P.And(F.Flow2(stateHost.Get, nonblank)),
		P.And(F.Flow2(statePort.Get, nonblank)),
		P.And(F.Flow2(stateDepositor.Get, nonblank)),
		P.And(F.Flow2(stateSpecies.Get, nonblank)),
	)
	validDepositor = F.Flow2(stateDepositor.Get, validEmail)
	recordHeader   = A.From(
		"strain_id", "descriptor", "pheno_id", "assay_id", "env_id",
		"note", "pmid", "assigned_by",
	)
	headerEq       = A.StrictEquals[string]()
	isRecordHeader = F.Pipe1(recordHeader, EQ.Equals(headerEq))
	blankStrainID  = F.Flow2(recordL.StrainID.Get, Str.IsEmpty)
	nonblankDesc   = F.Flow2(recordL.Descriptor.Get, nonblank)
)

func contextError(s State) error { return stateL.Context.Get(s).Err() }

// Valid checks options before any file or network access.
func Valid(s State) E.Either[error, State] {
	return F.Pipe6(
		s,
		E.FromPredicate(requiredOptions, F.Constant1[State](errSpec)),
		E.Chain(E.FromPredicate(validSource, F.Constant1[State](errBadSource))),
		E.Chain(E.FromPredicate(validS3IfBucket, F.Constant1[State](errS3Spec))),
		E.Chain(E.FromPredicate(bareNamesIfBucket, F.Constant1[State](errBucketName))),
		E.Chain(E.FromPredicate(validBatchIfBucket, F.Constant1[State](errBadBatch))),
		E.Chain(E.FromPredicate(validDepositor, F.Constant1[State](errBadDepositor))),
	)
}

func readHeaderRow(data []byte) E.Either[error, []string] {
	reader := bytes.NewReader(data)
	header, err := csv.NewReader(reader).Read()
	return E.TryCatchError(header, err)
}

// Check the exact header before filesql normalizes SQL column names.
func checkHeader(data []byte) E.Either[error, []byte] {
	return F.Pipe4(data, readHeaderRow,
		E.MapLeft[[]string](F.Constant1[error](errNoHeader)),
		E.Chain(E.FromPredicate(isRecordHeader, F.Constant1[[]string](errBadHeader))),
		E.Map[error](F.Constant1[[]string](data)),
	)
}

func rowHasStrainErr(line int, r Record) error {
	return fmt.Errorf("row %d: strain_id must be empty, got %q", line, recordL.StrainID.Get(r))
}

func rowMissingDescErr(line int, _ Record) error {
	return fmt.Errorf("row %d: missing descriptor", line)
}

func validateRow(idx int, r Record) E.Either[error, Record] {
	line := idx + csvFirstDataRow
	return F.Pipe3(r,
		E.FromPredicate(blankStrainID, F.Bind1st(rowHasStrainErr, line)),
		E.Chain(E.FromPredicate(nonblankDesc, F.Bind1st(rowMissingDescErr, line))),
		E.Chain(F.Bind1st(phenotype.ValidateFields, idx)))
}

func inputReadError(path string, err error) error {
	return fmt.Errorf("input %s: %w", path, err)
}

// ReadInput validates every row before the first stock request.
func ReadInput(s State) IOE.IOEither[error, []Record] {
	return F.Pipe8(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(
			F.Pipe1(isBucketSource, P.Fold(F.Flow2(stateInput.Get, IOEF.ReadFile), readS3Bytes)),
		),
		IOE.ChainEitherK(checkHeader),
		IOE.Chain(F.Bind1st(phenotype.ReadCSV, stateL.Context.Get(s))),
		IOE.ChainEitherK(
			E.FromPredicate(predarrays.IsNonEmpty[Record](), F.Constant1[[]Record](errEmptyInput)),
		),
		IOE.ChainEitherK(E.TraverseArrayWithIndex(validateRow)),
		IOE.MapLeft[[]Record](F.Bind1st(inputReadError, stateInput.Get(s))),
	)
}
