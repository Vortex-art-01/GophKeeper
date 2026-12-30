package grpcapi

import (
	"context"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
)

// vaultServer реализует сервис VaultService протокола. Владельца записей он
// всегда берёт из сессии: указать в запросе чужого пользователя нельзя.
type vaultServer struct {
	pb.UnimplementedVaultServiceServer

	vault VaultService
}

// ListChanges возвращает изменения после ревизии.
func (s *vaultServer) ListChanges(ctx context.Context, req *pb.ListChangesRequest) (*pb.ListChangesResponse, error) {
	page, err := s.vault.Changes(ctx, callerFrom(ctx).userID, req.GetSinceRevision(), int(req.GetPageSize()))
	if err != nil {
		return nil, err
	}

	resp := &pb.ListChangesResponse{NextRevision: page.NextRevision, HasMore: page.HasMore}
	for _, rec := range page.Records {
		resp.Records = append(resp.Records, recordToProto(rec))
	}

	return resp, nil
}

// GetRecord возвращает запись.
func (s *vaultServer) GetRecord(ctx context.Context, req *pb.GetRecordRequest) (*pb.GetRecordResponse, error) {
	rec, err := s.vault.Get(ctx, callerFrom(ctx).userID, req.GetId())
	if err != nil {
		return nil, err
	}

	return &pb.GetRecordResponse{Record: recordToProto(rec)}, nil
}

// PutRecord создаёт или изменяет запись.
func (s *vaultServer) PutRecord(ctx context.Context, req *pb.PutRecordRequest) (*pb.PutRecordResponse, error) {
	rec, err := s.vault.Put(ctx, callerFrom(ctx).userID, req.GetId(), req.GetBaseRevision(), req.GetPayload())
	if err != nil {
		return nil, err
	}

	return &pb.PutRecordResponse{Revision: rec.Revision, UpdatedAt: timestamppb.New(rec.UpdatedAt)}, nil
}

// DeleteRecord удаляет запись.
func (s *vaultServer) DeleteRecord(ctx context.Context, req *pb.DeleteRecordRequest) (*pb.DeleteRecordResponse, error) {
	rec, err := s.vault.Delete(ctx, callerFrom(ctx).userID, req.GetId(), req.GetBaseRevision())
	if err != nil {
		return nil, err
	}

	return &pb.DeleteRecordResponse{Revision: rec.Revision, UpdatedAt: timestamppb.New(rec.UpdatedAt)}, nil
}

// recordToProto переводит запись в сообщение протокола.
func recordToProto(rec storage.Record) *pb.Record {
	return &pb.Record{
		Id:        rec.ID,
		Revision:  rec.Revision,
		Deleted:   rec.Deleted,
		Payload:   rec.Payload,
		UpdatedAt: timestamppb.New(rec.UpdatedAt),
	}
}
