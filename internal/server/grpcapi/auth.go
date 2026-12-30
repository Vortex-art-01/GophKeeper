package grpcapi

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/auth"
)

// authServer реализует сервис AuthService протокола.
type authServer struct {
	pb.UnimplementedAuthServiceServer

	auth AuthService
}

// GetKDFParams возвращает параметры вывода ключей.
func (s *authServer) GetKDFParams(ctx context.Context, req *pb.GetKDFParamsRequest) (*pb.GetKDFParamsResponse, error) {
	params, err := s.auth.KDFParams(ctx, req.GetLogin())
	if err != nil {
		return nil, err
	}

	return &pb.GetKDFParamsResponse{Kdf: protocol.KDFToProto(params)}, nil
}

// Register создаёт учётную запись.
func (s *authServer) Register(ctx context.Context, req *pb.RegisterRequest) (*pb.RegisterResponse, error) {
	params, err := protocol.KDFFromProto(req.GetKdf())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", auth.ErrInvalidArgument, err)
	}

	token, err := s.auth.Register(ctx, auth.Registration{
		Login:      req.GetLogin(),
		AuthKey:    req.GetAuthKey(),
		KDF:        params,
		WrappedKey: req.GetWrappedVaultKey(),
	})
	if err != nil {
		return nil, err
	}

	return &pb.RegisterResponse{Session: sessionToProto(token)}, nil
}

// Login открывает сессию.
func (s *authServer) Login(ctx context.Context, req *pb.LoginRequest) (*pb.LoginResponse, error) {
	token, wrappedKey, err := s.auth.Login(ctx, req.GetLogin(), req.GetAuthKey())
	if err != nil {
		return nil, err
	}

	return &pb.LoginResponse{Session: sessionToProto(token), WrappedVaultKey: wrappedKey}, nil
}

// Logout закрывает сессию, из которой пришёл запрос.
func (s *authServer) Logout(ctx context.Context, _ *pb.LogoutRequest) (*pb.LogoutResponse, error) {
	if err := s.auth.Logout(ctx, callerFrom(ctx).token); err != nil {
		return nil, err
	}

	return &pb.LogoutResponse{}, nil
}

// sessionToProto переводит токен сессии в сообщение протокола.
func sessionToProto(token auth.Token) *pb.Session {
	return &pb.Session{Token: token.Value, ExpiresAt: timestamppb.New(token.ExpiresAt)}
}
