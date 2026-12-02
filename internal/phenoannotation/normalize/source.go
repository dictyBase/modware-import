package normalize

import (
	"fmt"
	"io/fs"
	"os"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	FILE "github.com/IBM/fp-go/v2/file"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predfs "github.com/dictyBase/fp-go-loom/predicate/fs"
)

var (
	// liveState is an IOEither that checks the context for cancellation. It returns
	// an error if the context is canceled or times out.
	liveState = E.FromError(contextError)

	readDir = IOE.Eitherize1(os.ReadDir)
	// entryInfo is a helper to convert DirEntry.Info to an IOEither. The
	// error is always non-nil, so the result is always an error when the
	// DirEntry is a symbolic link to a non-existent file.
	entryInfo = IOE.Eitherize1(fs.DirEntry.Info)
)

// isCreateWorkbookEntry returns true for a create workbook. The name must start with
// "Phenotype_annotation_" and end with ".xlsx". The file must be a regular
// file, not a directory or symbolic link.
func isCreateWorkbookEntry(e fs.DirEntry) bool {
	return F.Pipe2(
		e,
		fs.DirEntry.Name,
		F.Pipe1(
			Str.HasPrefix("Phenotype_annotation_"),
			P.And(Str.HasSuffix(".xlsx")),
		),
	)
}

// Valid checks the options before any file access. A folder or an output
// path of only spaces is not a path.
func Valid(s State) E.Either[error, State] {
	return F.Pipe1(
		s,
		E.FromPredicate(
			F.Pipe1(
				F.Flow2(stateFolder.Get, nonblank),
				P.And(F.Flow2(stateOut.Get, nonblank)),
			),
			F.Constant1[State](errSpec),
		),
	)
}

func contextError(s State) error { return stateL.Context.Get(s).Err() }

func noWorkbookErr(dir string, _ []string) error {
	return fmt.Errorf("no create workbook in %s", dir)
}

// workbookPaths returns the paths of the create workbooks in the folder. The
// paths are sorted by name. The folder is joined with the file name to form
// the path.
func workbookPaths(dir string, infos []fs.FileInfo) []string {
	return F.Pipe2(
		infos,
		A.Filter(predfs.IsRegularInfo),
		A.Map(F.Flow3(fs.FileInfo.Name, FILE.Join, En.Read(dir))),
	)
}

// SelectFiles returns the paths of the create workbooks in the folder. The
// paths are sorted by name. The folder is joined with the file name to form
// the path. It returns an error if the folder does not exist or is not a
// directory, or if there are no create workbooks in the folder.
func SelectFiles(s State) IOE.IOEither[error, []string] {
	dir := stateFolder.Get(s)

	return F.Pipe8(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](stateFolder.Get),
		IOE.Chain(readDir),
		IOE.Map[error](A.Filter(isCreateWorkbookEntry)),
		IOE.Chain(IOE.TraverseArraySeq(entryInfo)),
		IOE.Map[error](F.Bind1st(workbookPaths, dir)),
		IOE.ChainEitherK(E.FromPredicate(
			predarrays.IsNonEmpty[string](),
			F.Bind1st(noWorkbookErr, dir),
		)),
	)
}
