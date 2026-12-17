package cli

import (
	"context"

	A "github.com/IBM/fp-go/v2/array"
	F "github.com/IBM/fp-go/v2/function"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	cli "github.com/urfave/cli/v3"

	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
)

// The helpers in this file serve the hooks and the actions of each
// phenoannotation subcommand that calls the stock and annotation gRPC services.

var (
	grpcFlagNames = A.From(
		"stock-grpc-host",
		"stock-grpc-port",
		"annotation-grpc-host",
		"annotation-grpc-port",
	)

	phenotypeResourcesL = phenotype.MakeResourcesLenses()
)

// hasGRPCFlags reports whether all the gRPC host and port flags have a value.
// When one is blank, Before opens nothing so cli/v3 can report the missing
// required flag.
func hasGRPCFlags(c *cli.Command) bool {
	return F.Pipe3(
		grpcFlagNames,
		A.Map(c.String),
		A.Filter(P.Not(nonblank)),
		A.IsEmpty[string],
	)
}

func beforeErr(ctx context.Context, err error) PR.Pair[context.Context, error] {
	return PR.MakePair(ctx, err)
}

func beforeOK(ctx context.Context) PR.Pair[context.Context, error] {
	return PR.MakePair(ctx, error(nil))
}

// phenotypeCommandState builds the shared phenotype State with the context and
// the shared flag options of one run.
func phenotypeCommandState(ctx context.Context, c *cli.Command) phenotype.State {
	return F.Pipe2(
		phenotype.State{},
		phenotypeStateL.Context.Set(ctx),
		F.Pipe2(c, toPhenotypeOptions, phenotypeStateL.Options.Set),
	)
}

// phenotypeResources starts the shared Resources of one run with the logger
// and the log file that setupLogger opened.
func phenotypeResources(out logOutput) phenotype.Resources {
	return F.Pipe2(
		phenotype.Resources{},
		F.Pipe2(out, logOutputL.Logger.Get, phenotypeResourcesL.Logger.Set),
		F.Pipe2(out, logOutputL.LogFile.Get, phenotypeResourcesL.LogFile.Set),
	)
}
