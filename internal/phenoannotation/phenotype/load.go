package phenotype

import (
	"fmt"
	"net"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	arrutils "github.com/dictyBase/fp-go-loom/array"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

var (
	isAlreadyExists     = F.Flow2(status.Code, F.Bind1st(grpcCodeEq.Equals, codes.AlreadyExists))
	isSkippablePhenoErr = F.Pipe1(isNotFound, P.Or(isAlreadyExists))
)

func toProtoTermID(id string) string {
	return strings.ReplaceAll(id, ":", "_")
}

// fp-go:allow-struct-literal protobuf request message has no fp-go lenses
func newPhenotypeRequest(_ State, r Record) *annopb.NewPhenotype {
	return &annopb.NewPhenotype{
		Data: &annopb.NewPhenotype_Data{
			Type: phenotypeResourceType,
			Attributes: &annopb.NewPhenotypeAttributes{
				EntryId:     recordL.StrainID.Get(r),
				Phenotype:   toProtoTermID(recordL.PhenoID.Get(r)),
				PubmedId:    recordL.PMID.Get(r),
				Environment: toProtoTermID(recordL.EnvID.Get(r)),
				Assay:       toProtoTermID(recordL.AssayID.Get(r)),
				Note:        recordL.Note.Get(r),
				CreatedBy:   recordL.AssignedBy.Get(r),
			},
		},
	}
}

func (s State) callCreatePhenotype(
	req *annopb.NewPhenotype,
) IOE.IOEither[error, *annopb.TaggedAnnotationGroup] {
	return IOE.TryCatchError(func() (*annopb.TaggedAnnotationGroup, error) {
		return stateL.Anno.Get(s).CreatePhenotype(
			stateL.Context.Get(s),
			req,
		)
	})
}

func (s State) logCreated(r Record, grp *annopb.TaggedAnnotationGroup) {
	s.logger().Info(
		"created phenotype",
		"group_id", grp.GetGroupId(),
		"strain_id", recordL.StrainID.Get(r),
		"pheno_id", recordL.PhenoID.Get(r),
		"pmid", recordL.PMID.Get(r),
		"assigned_by", recordL.AssignedBy.Get(r),
	)
}

func (s State) logSkipped(r Record, err error) {
	s.logger().Warn(
		"skipped phenotype",
		"strain_id", recordL.StrainID.Get(r),
		"pheno_id", recordL.PhenoID.Get(r),
		"pmid", recordL.PMID.Get(r),
		"assigned_by", recordL.AssignedBy.Get(r),
		"error", err,
	)
}

func (s State) skipPhenotype(
	r Record,
	err error,
) IOE.IOEither[error, O.Option[*annopb.TaggedAnnotationGroup]] {
	return F.Pipe3(
		err,
		IOE.Of[error, error],
		IOE.ChainFirstConsumer[error](func(skipErr error) {
			s.logSkipped(r, skipErr)
		}),
		IOE.Map[error](
			F.Constant1[error](O.None[*annopb.TaggedAnnotationGroup]()),
		),
	)
}

func (s State) recoverSkipped(
	r Record,
	err error,
) IOE.IOEither[error, O.Option[*annopb.TaggedAnnotationGroup]] {
	return F.Pipe1(
		err,
		F.Pipe1(
			isSkippablePhenoErr,
			P.Fold(
				IOE.Left[O.Option[*annopb.TaggedAnnotationGroup], error],
				F.Bind1st(s.skipPhenotype, r),
			),
		),
	)
}

// CreatePhenotype writes one row using s.Context and s.Anno. A tolerated
// domain error (codes.NotFound or codes.AlreadyExists) is logged as a warning
// and returned as O.None.
func (s State) CreatePhenotype(
	r Record,
) IOE.IOEither[error, O.Option[*annopb.TaggedAnnotationGroup]] {
	return F.Pipe7(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](F.Bind2nd(newPhenotypeRequest, r)),
		IOE.Chain(s.callCreatePhenotype),
		IOE.ChainFirstConsumer[error](func(grp *annopb.TaggedAnnotationGroup) {
			s.logCreated(r, grp)
		}),
		IOE.Map[error](O.Some[*annopb.TaggedAnnotationGroup]),
		IOE.OrElse(F.Bind1st(s.recoverSkipped, r)),
	)
}

// LogStats logs the planned, created, and skipped phenotype counts of the run.
func (s State) LogStats() {
	s.logger().Info(
		"create-phenotypes summary",
		"total_phenotypes", StateTotalPhenotypes.Get(s),
		"created_phenotypes", StateCreatedPhenotypes.Get(s),
		"skipped_phenotypes", StateSkippedPhenotypes.Get(s),
	)
}

func recordPhenotypeStats(
	s State,
	results []O.Option[*annopb.TaggedAnnotationGroup],
) State {
	total := A.Size(results)
	created := F.Pipe2(
		results,
		arrutils.Compact[*annopb.TaggedAnnotationGroup],
		A.Size[*annopb.TaggedAnnotationGroup],
	)
	return F.Pipe3(
		s,
		StateTotalPhenotypes.Set(total),
		StateCreatedPhenotypes.Set(created),
		StateSkippedPhenotypes.Set(total-created),
	)
}

// Load creates each phenotype sequentially with CreatePhenotype and records
// the total, created, and skipped counts.
func Load(s State) IOE.IOEither[error, State] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](stateL.Rows.Get),
		IOE.Chain(TraverseSeq(s.CreatePhenotype)),
		IOE.Map[error](F.Bind1st(recordPhenotypeStats, s)),
	)
}

func dialGRPCError(label string, err error) error {
	return fmt.Errorf("connect %s: %w", label, err)
}

// DialGRPC opens a service connection on demand.
func DialGRPC(service, host, port string) IOE.IOEither[error, *grpc.ClientConn] {
	target := net.JoinHostPort(host, port)
	return F.Pipe1(
		IOE.TryCatchError(func() (*grpc.ClientConn, error) {
			return grpc.NewClient(
				target,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			)
		}),
		IOE.MapLeft[*grpc.ClientConn](
			F.Bind1st(dialGRPCError, fmt.Sprintf("%s gRPC %s", service, target)),
		),
	)
}
