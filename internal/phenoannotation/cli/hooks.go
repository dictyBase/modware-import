package cli

import (
	"context"

	A "github.com/IBM/fp-go/v2/array"
	F "github.com/IBM/fp-go/v2/function"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	cli "github.com/urfave/cli/v3"
)

// The helpers in this file serve the Before hook of each phenoannotation
// subcommand that calls the stock and annotation gRPC services.

var grpcFlagNames = A.From(
	"stock-grpc-host",
	"stock-grpc-port",
	"annotation-grpc-host",
	"annotation-grpc-port",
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
