package phenotype

import (
	A "github.com/IBM/fp-go/v2/array"
	F "github.com/IBM/fp-go/v2/function"
	L "github.com/IBM/fp-go/v2/optics/lens"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	T "github.com/IBM/fp-go/v2/tuple"
	"golang.org/x/exp/collection/set"
)

type (
	planEnv   T.Tuple2[map[string]string, set.Set[PhenoKey]]
	planEntry = T.Tuple2[planAcc, Record]
)

func makePlanned(r Record, rank int64, status string) Planned {
	return F.Pipe3(
		Planned{},
		plannedL.Record.Set(r),
		plannedL.Rank.Set(rank),
		plannedL.Status.Set(status),
	)
}

func currentRank(acc planAcc, strainID string) int64 {
	return F.Pipe2(
		planAccL.Ranks.Get(acc),
		R.Lookup[int64](strainID),
		O.GetOrElse(F.Constant(int64(0))),
	)
}

func appendPlannedRow(row Planned, acc planAcc) planAcc {
	return F.Pipe1(
		acc,
		F.Pipe1(planAccL.Out, L.Modify[planAcc](F.Bind2nd(A.Append[Planned], row))),
	)
}

func appendSkipped(entry planEntry) planAcc {
	row := makePlanned(entry.F2, 0, statusSkipped)
	return appendPlannedRow(row, entry.F1)
}

func appendCreated(entry planEntry) planAcc {
	strainID := recordL.StrainID.Get(entry.F2)
	rank := currentRank(entry.F1, strainID)
	row := makePlanned(entry.F2, rank, statusCreated)
	return F.Pipe2(
		entry.F1,
		F.Pipe1(planAccL.Ranks, L.Modify[planAcc](R.UpsertAt(strainID, rank+1))),
		F.Bind1st(appendPlannedRow, row),
	)
}

func (env planEnv) stepPlan(acc planAcc, r Record) planAcc {
	return F.Pipe2(
		r,
		F.Bind1st(T.MakeTuple2[planAcc, Record], acc),
		F.Pipe1(
			F.Flow3(
				T.Second[planAcc, Record],
				F.Bind1st(rowPhenoKey, env.F1),
				env.F2.Contains,
			),
			P.Fold(appendCreated, appendSkipped),
		),
	)
}

// BuildPlan assigns a status (created or skipped) and per-strain rank to each
// input row by checking (strain_id, phenotype_term) membership against existing.
func BuildPlan(
	rows []Record,
	labels map[string]string,
	existing Existing,
) []Planned {
	ranks := F.Pipe2(
		existing,
		existingL.NextRanks.Get,
		R.Clone[string](F.Identity[int64]),
	)
	seed := F.Pipe2(
		planAcc{},
		planAccL.Ranks.Set(ranks),
		planAccL.Out.Set(A.Empty[Planned]()),
	)
	env := planEnv(T.MakeTuple2(labels, existingL.Phenos.Get(existing)))
	return F.Pipe2(
		rows,
		A.Reduce(env.stepPlan, seed),
		planAccL.Out.Get,
	)
}
