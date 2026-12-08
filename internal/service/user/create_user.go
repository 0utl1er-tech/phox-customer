package user

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	userv1 "github.com/0utl1er-tech/phox-customer/gen/pb/user/v1"
	"github.com/0utl1er-tech/phox-customer/internal/service/auth"
)

// CreateUser は本人の User 行を作る RPC として残っているが、実際の行は
// 認証 interceptor が初回リクエストで JIT 作成する (会社は起動時に決めた
// 既定の会社)。ここで作り直すことはしない。
//
// 以前はリクエストの company_id で行を作っていたため、行が無い状況で
// 呼ばれると任意の会社に自分を入れられた。company_id はサーバーで無視し
// (proto コメント参照)、行が既にあれば AlreadyExists を返す。
func (s *UserService) CreateUser(
	ctx context.Context,
	req *connect.Request[userv1.CreateUserRequest],
) (*connect.Response[userv1.CreateUserResponse], error) {
	token, err := auth.AuthorizeUser(ctx)
	if err != nil {
		return nil, err
	}

	if _, err := s.queries.GetUser(ctx, token.Subject()); err == nil {
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("user already exists"))
	}
	return nil, connect.NewError(connect.CodeFailedPrecondition,
		errors.New("user row is created on first sign-in; CreateUser cannot choose a company"))
}
