package normalize

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	"github.com/xuri/excelize/v2"
)

var (
	wantsSheet = F.Pipe1(Str.IsNonEmpty, P.ContraMap(requestL.Want.Get))
	// chooseSheet uses the first worksheet when the option is empty.
	chooseSheet = F.Pipe1(wantsSheet, P.Fold(firstSheet, namedSheet))

	makeRow   = F.Bind12of4(rowAt)
	foldSheet = F.Bind12of3(foldRows)
)

// openWorkbook lazily opens the workbook at path.
func openWorkbook(path string) IOE.IOEither[error, *excelize.File] {
	return IOE.TryCatchError(func() (*excelize.File, error) {
		return excelize.OpenFile(path)
	})
}

// expandCells puts the cells of one row in internal column order.
func expandCells(layout Layout, cells []string) []string {
	return F.Pipe1(
		layoutColumns[layout],
		A.Map(F.Bind1st(cellAt, cells)),
	)
}

// overflow returns the first nonblank cell after the last header column.
func overflow(layout Layout, cells []string) string {
	return F.Pipe2(
		cells,
		A.SliceRight[string](layoutWidth[layout]),
		firstNonblank,
	)
}

// toSourceRow aligns one raw worksheet row to the internal column order,
// keeping both raw cells (for diagnostics) and trimmed cells (for checks).
func toSourceRow(file string, layout Layout, row int, cells []string) SourceRow {
	expanded := expandCells(layout, cells)
	trimmed := F.Pipe1(expanded, A.Map(strings.TrimSpace))

	return F.Pipe4(
		SourceRow{},
		rowL.Origin.Set(F.Pipe2(Origin{}, originL.File.Set(file), originL.Row.Set(row))),
		rowL.Raw.Set(toCells(expanded)),
		rowL.Clean.Set(toCells(trimmed)),
		rowL.Extra.Set(overflow(layout, cells)),
	)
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

// rowAt builds a SourceRow for the i-th data row (0-based after the header).
func rowAt(file string, layout Layout, idx int, cells []string) SourceRow {
	return toSourceRow(file, layout, idx+firstDataRow, cells)
}

// foldRows converts data rows (rows[1:]) into a Batch under layout.
func foldRows(file string, rows [][]string, layout Layout) Batch {
	return F.Pipe3(
		rows,
		A.SliceRight[[]string](1),
		A.MapWithIndex(makeRow(file, layout)),
		A.Reduce(addRow, Batch{}),
	)
}

// parseRows decodes the header on row 1 and folds the remaining rows into a Batch.
func parseRows(file string, rows [][]string) E.Either[error, Batch] {
	return F.Pipe4(
		rows,
		A.Head[[]string],
		E.FromOption[[]string](F.Constant(errNoHeader)),
		E.Chain(decodeHeader),
		E.Map[error](foldSheet(file, rows)),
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
		IOE.ChainEitherK(F.Bind1st(parseRows, filepath.Base(book.Path))),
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
