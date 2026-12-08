package phenotype

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type fakeStockServer struct {
	stockpb.UnimplementedStockServiceServer
	mu       sync.Mutex
	known    map[string]bool
	getCalls []string
	forceErr error
}

func (s *fakeStockServer) GetStrain(
	_ context.Context,
	req *stockpb.StockId,
) (*stockpb.Strain, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getCalls = append(s.getCalls, req.GetId())
	if s.forceErr != nil {
		return nil, s.forceErr
	}
	if !s.known[req.GetId()] {
		return nil, status.Error(codes.NotFound, "strain not found")
	}
	return &stockpb.Strain{
		Data: &stockpb.Strain_Data{
			Type: "strain",
			Id:   req.GetId(),
		},
	}, nil
}

type fakeAnnoServer struct {
	annopb.UnimplementedTaggedAnnotationServiceServer
	mu               sync.Mutex
	tags             map[string]*annopb.AnnotationTag
	annos            []*annopb.TaggedAnnotation_Data
	groups           []*annopb.TaggedAnnotationGroup
	pageSize         int
	tagCalls         int
	createAnnoCalls  int
	createGroupCalls int
	listGroupCalls   int
	listAnnoCalls    int
	deletedReqs      []*annopb.DeleteAnnotationRequest
	failCreateAnnoAt int
	failCreateGroup  bool
	failDeleteErr    error
	nextAnnoID       int
	nextGroupID      int
	listGroupFn      func(*annopb.ListGroupParameters) (*annopb.TaggedAnnotationGroupCollection, error)
	listAnnoFn       func(*annopb.ListParameters) (*annopb.TaggedAnnotationCollection, error)
}

func (s *fakeAnnoServer) GetAnnotationTag(
	_ context.Context,
	req *annopb.TagRequest,
) (*annopb.AnnotationTag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tagCalls++
	tag, ok := s.tags[termKey(req.GetOntology(), req.GetName())]
	if !ok {
		return nil, status.Error(codes.NotFound, "tag not found")
	}
	return tag, nil
}

func parseFilterEntryID(filter string) string {
	for part := range strings.SplitSeq(filter, ";") {
		if id, ok := strings.CutPrefix(part, "entry_id==="); ok {
			return id
		}
		if id, ok := strings.CutPrefix(part, "entry_id=="); ok {
			return id
		}
	}
	return ""
}

func pageSlice(total, cursor, reqLimit, override int) (int, int, int64) {
	if cursor >= total {
		return total, total, 0
	}
	limit := override
	if limit <= 0 {
		limit = reqLimit
	}
	if limit <= 0 {
		limit = 100
	}
	end := min(cursor+limit, total)
	if end < total {
		return cursor, end, int64(end)
	}
	return cursor, end, 0
}

func (s *fakeAnnoServer) ListAnnotationGroups(
	_ context.Context,
	req *annopb.ListGroupParameters,
) (*annopb.TaggedAnnotationGroupCollection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listGroupCalls++
	if s.listGroupFn != nil {
		return s.listGroupFn(req)
	}
	entryID := parseFilterEntryID(req.GetFilter())
	var matching []*annopb.TaggedAnnotationGroup
	for _, g := range s.groups {
		if len(g.GetData()) > 0 && g.GetData()[0].GetAttributes().GetEntryId() == entryID {
			matching = append(matching, g)
		}
	}
	if len(matching) == 0 {
		return nil, status.Error(codes.NotFound, "no groups")
	}
	start, end, nextCursor := pageSlice(
		len(matching),
		int(req.GetCursor()),
		int(req.GetLimit()),
		s.pageSize,
	)
	data := make([]*annopb.TaggedAnnotationGroupCollection_Data, 0, end-start)
	for _, g := range matching[start:end] {
		data = append(data, &annopb.TaggedAnnotationGroupCollection_Data{
			Type:  "annotation_group",
			Group: g,
		})
	}
	return &annopb.TaggedAnnotationGroupCollection{
		Data: data,
		Meta: &annopb.Meta{Limit: req.GetLimit(), NextCursor: nextCursor},
	}, nil
}

func (s *fakeAnnoServer) ListAnnotations(
	_ context.Context,
	req *annopb.ListParameters,
) (*annopb.TaggedAnnotationCollection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listAnnoCalls++
	if s.listAnnoFn != nil {
		return s.listAnnoFn(req)
	}
	entryID := parseFilterEntryID(req.GetFilter())
	var matching []*annopb.TaggedAnnotation_Data
	for _, a := range s.annos {
		if a.GetAttributes().GetEntryId() == entryID {
			matching = append(matching, a)
		}
	}
	if len(matching) == 0 {
		return nil, status.Error(codes.NotFound, "no annotations")
	}
	start, end, nextCursor := pageSlice(
		len(matching),
		int(req.GetCursor()),
		int(req.GetLimit()),
		s.pageSize,
	)
	data := make([]*annopb.TaggedAnnotationCollection_Data, 0, end-start)
	for _, a := range matching[start:end] {
		data = append(data, &annopb.TaggedAnnotationCollection_Data{
			Type:       a.GetType(),
			Id:         a.GetId(),
			Attributes: a.GetAttributes(),
		})
	}
	return &annopb.TaggedAnnotationCollection{
		Data: data,
		Meta: &annopb.Meta{Limit: req.GetLimit(), NextCursor: nextCursor},
	}, nil
}

func (s *fakeAnnoServer) CreateAnnotation(
	_ context.Context,
	req *annopb.NewTaggedAnnotation,
) (*annopb.TaggedAnnotation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createAnnoCalls++
	if s.failCreateAnnoAt > 0 && s.createAnnoCalls == s.failCreateAnnoAt {
		return nil, status.Error(codes.Internal, "injected create annotation failure")
	}
	s.nextAnnoID++
	id := fmt.Sprintf("anno-%d", s.nextAnnoID)
	attrs := req.GetData().GetAttributes()
	tagName := attrs.GetTag()
	if tag, ok := s.tags[termKey(attrs.GetOntology(), tagName)]; ok {
		tagName = tag.GetName()
	}
	stored := &annopb.TaggedAnnotation_Data{
		Type: req.GetData().GetType(),
		Id:   id,
		Attributes: &annopb.TaggedAnnotationAttributes{
			Value:     attrs.GetValue(),
			CreatedBy: attrs.GetCreatedBy(),
			Tag:       tagName,
			EntryId:   attrs.GetEntryId(),
			Ontology:  attrs.GetOntology(),
			Rank:      attrs.GetRank(),
		},
	}
	s.annos = append(s.annos, stored)
	return &annopb.TaggedAnnotation{Data: stored}, nil
}

func (s *fakeAnnoServer) DeleteAnnotation(
	_ context.Context,
	req *annopb.DeleteAnnotationRequest,
) (*emptypb.Empty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletedReqs = append(s.deletedReqs, req)
	if s.failDeleteErr != nil {
		return nil, s.failDeleteErr
	}
	kept := s.annos[:0]
	for _, a := range s.annos {
		if a.GetId() != req.GetId() {
			kept = append(kept, a)
		}
	}
	s.annos = kept
	return &emptypb.Empty{}, nil
}

func (s *fakeAnnoServer) CreateAnnotationGroup(
	_ context.Context,
	req *annopb.AnnotationIdList,
) (*annopb.TaggedAnnotationGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createGroupCalls++
	if s.failCreateGroup {
		return nil, status.Error(codes.Internal, "injected create group failure")
	}
	byID := make(map[string]*annopb.TaggedAnnotation_Data, len(s.annos))
	for _, a := range s.annos {
		byID[a.GetId()] = a
	}
	items := make([]*annopb.TaggedAnnotationGroup_Data, 0, len(req.GetIds()))
	for _, id := range req.GetIds() {
		a, ok := byID[id]
		if !ok {
			return nil, status.Errorf(codes.NotFound, "annotation %s not found", id)
		}
		items = append(items, &annopb.TaggedAnnotationGroup_Data{
			Type:       a.GetType(),
			Id:         a.GetId(),
			Attributes: a.GetAttributes(),
		})
	}
	s.nextGroupID++
	grp := &annopb.TaggedAnnotationGroup{
		GroupId: fmt.Sprintf("grp-%d", s.nextGroupID),
		Data:    items,
	}
	s.groups = append(s.groups, grp)
	return grp, nil
}

func startFakeServers(
	t *testing.T,
	stock *fakeStockServer,
	anno *fakeAnnoServer,
	opts ...grpc.ServerOption,
) (string, string) {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	check(t, err)
	gs := grpc.NewServer(opts...)
	stockpb.RegisterStockServiceServer(gs, stock)
	annopb.RegisterTaggedAnnotationServiceServer(gs, anno)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = gs.Serve(lis)
	}()
	t.Cleanup(func() {
		gs.Stop()
		<-done
	})
	host, port, err := net.SplitHostPort(lis.Addr().String())
	check(t, err)
	return host, port
}

func dialFakeClients(
	t *testing.T,
	stock *fakeStockServer,
	anno *fakeAnnoServer,
) (stockpb.StockServiceClient, annopb.TaggedAnnotationServiceClient) {
	t.Helper()
	host, port := startFakeServers(t, stock, anno)
	conn, err := grpc.NewClient(
		net.JoinHostPort(host, port),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	check(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return stockpb.NewStockServiceClient(conn), annopb.NewTaggedAnnotationServiceClient(conn)
}
