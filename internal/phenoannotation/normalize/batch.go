package normalize

import (
	A "github.com/IBM/fp-go/v2/array"
	F "github.com/IBM/fp-go/v2/function"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
)

var hasStrainID = F.Flow2(recordL.StrainID.Get, Str.IsNonEmpty)

// toBatch splits clean records into existing-strain and new-strain slices.
func toBatch(records []Record) Batch {
	return F.Pipe2(
		Batch{},
		batchL.Existing.Set(F.Pipe1(records, A.Filter(hasStrainID))),
		batchL.New.Set(F.Pipe1(records, A.Filter(P.Not(hasStrainID)))),
	)
}

// joinBatch appends batch b after batch a. It keeps the row order.
func joinBatch(a, b Batch) Batch {
	return F.Pipe2(
		a,
		batchL.Existing.Set(A.ArrayConcatAll(batchL.Existing.Get(a), batchL.Existing.Get(b))),
		batchL.New.Set(A.ArrayConcatAll(batchL.New.Get(a), batchL.New.Get(b))),
	)
}
