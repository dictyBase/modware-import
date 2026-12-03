package normalize

import (
	"fmt"
	"slices"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	EQ "github.com/IBM/fp-go/v2/eq"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	MO "github.com/dictyBase/fp-go-loom/matchopt"
	"github.com/xuri/excelize/v2"
)

var (
	wantsSheet = F.Pipe1(Str.IsNonEmpty, P.ContraMap(requestL.Want.Get))
	// chooseSheet uses the first worksheet when the option is empty.
	chooseSheet = F.Pipe1(wantsSheet, P.Fold(firstSheet, namedSheet))

	isShortLayout    = F.Pipe1(LayoutShort, EQ.Equals(layoutEq))
	isExtendedLayout = F.Pipe1(LayoutExtended, EQ.Equals(layoutEq))

	// rowParser picks the row-to-Record parser for the worksheet layout.
	rowParser = MO.Match(
		F.Constant1[[]string](Record{}),
		[]O.Kleisli[Layout, func([]string) Record]{
			MO.Const(isShortLayout, shortRecord),
			MO.Const(isExtendedLayout, extendedRecord),
		},
	)
)

// openWorkbook lazily opens the workbook at path.
func openWorkbook(path string) IOE.IOEither[error, *excelize.File] {
	return IOE.TryCatchError(func() (*excelize.File, error) {
		return excelize.OpenFile(path)
	})
}

func missingSheet(want string) error { return fmt.Errorf("missing worksheet %q", want) }

// firstSheet returns the first worksheet in workbook order.
func firstSheet(r sheetRequest) E.Either[error, string] {
	return F.Pipe3(
		r,
		requestL.Names.Get,
		A.Head[string],
		E.FromOption[string](F.Constant(errNoSheet)),
	)
}

func namedSheet(r sheetRequest) E.Either[error, string] {
	return F.Pipe2(
		r,
		requestL.Want.Get,
		E.FromPredicate(F.Bind1st(slices.Contains[[]string], requestL.Names.Get(r)), missingSheet),
	)
}

// getRows reads all rows of sheet name into memory.
func getRows(book *excelize.File, name string) IOE.IOEither[error, [][]string] {
	return IOE.TryCatchError(func() ([][]string, error) {
		return book.GetRows(name)
	})
}

// foldRows drops the header, trims cells, maps rows to Records by layout,
// filters valid records, and splits them into a Batch.
func foldRows(rows [][]string, layout Layout) Batch {
	return F.Pipe5(
		rows,
		A.SliceRight[[]string](1),
		A.Map(A.Map(strings.TrimSpace)),
		A.Map(rowParser(layout)),
		A.Filter(validRecord),
		toBatch,
	)
}

// parseRows decodes the header on row 1 and folds the remaining rows into a Batch.
func parseRows(rows [][]string) E.Either[error, Batch] {
	return F.Pipe4(
		rows,
		A.Head[[]string],
		E.FromOption[[]string](F.Constant(errNoHeader)),
		E.Chain(decodeHeader),
		E.Map[error](F.Bind1st(foldRows, rows)),
	)
}

func workbookError(path string, err error) error {
	return fmt.Errorf("workbook %s: %w", path, err)
}

// pickSheet chooses a worksheet from the --sheet option and the
// worksheet names of a workbook.
func pickSheet(want string, names []string) E.Either[error, string] {
	return F.Pipe3(
		sheetRequest{},
		requestL.Want.Set(want),
		requestL.Names.Set(names),
		chooseSheet,
	)
}

// readBook chooses the worksheet of an open workbook, loads its rows,
// and parses them into a Batch.
func (s State) readBook(book *excelize.File) IOE.IOEither[error, Batch] {
	return F.Pipe4(
		book.GetSheetList(),
		IOE.Of[error, []string],
		IOE.ChainEitherK(F.Bind1st(pickSheet, stateSheet.Get(s))),
		IOE.Chain(F.Bind1st(getRows, book)),
		IOE.ChainEitherK(parseRows),
	)
}

// readWorkbook checks the context, opens and reads one workbook, closes
// it, and names the workbook in an error.
func (s State) readWorkbook(path string) IOE.IOEither[error, Batch] {
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](F.Pipe1(
			s.readBook,
			IOE.WithResource[Batch](openWorkbook(path), IOEF.Close[*excelize.File]),
		))),
		IOE.MapLeft[Batch](F.Bind1st(workbookError, path)),
	)
}

// ReadFiles reads the selected workbooks one at a time, in order, and
// joins their batches.
func ReadFiles(s State) IOE.IOEither[error, Batch] {
	return F.Pipe3(
		s,
		stateL.Files.Get,
		IOE.TraverseArraySeq(s.readWorkbook),
		IOE.Map[error](A.Reduce(joinBatch, Batch{})),
	)
}
