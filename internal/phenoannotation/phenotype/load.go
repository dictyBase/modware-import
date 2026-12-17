package phenotype

import (
	"fmt"
	"net"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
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

// CreatePhenotype writes one row using s.Context and s.Anno.
func (s State) CreatePhenotype(r Record) IOE.IOEither[error, *annopb.TaggedAnnotationGroup] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](F.Bind2nd(newPhenotypeRequest, r)),
		IOE.Chain(s.callCreatePhenotype),
		IOE.ChainFirstConsumer[error](func(grp *annopb.TaggedAnnotationGroup) {
			s.logCreated(r, grp)
		}),
	)
}

// LogStats logs the planned and created phenotype counts of the run.
func (s State) LogStats() {
	s.logger().Info(
		"create-phenotypes summary",
		"total_phenotypes", StateTotalPhenotypes.Get(s),
		"created_phenotypes", StateCreatedPhenotypes.Get(s),
	)
}

func totalPhenotypes(s State) int {
	return F.Pipe2(s, stateL.Rows.Get, A.Size[Record])
}

// createRows creates the phenotype of each row in file sequence, stops on the
// first error, and records the created count on s.
func createRows(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		stateL.Rows.Get,
		TraverseSeq(s.CreatePhenotype),
		IOE.Map[error](F.Flow3(
			A.Size[*annopb.TaggedAnnotationGroup],
			StateCreatedPhenotypes.Set,
			En.Read(s),
		)),
	)
}

// Load counts the planned phenotypes, then creates each one sequentially with
// CreatePhenotype and records the created count.
func Load(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Let[error](StateTotalPhenotypes.Set, totalPhenotypes),
		IOE.Chain(createRows),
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
