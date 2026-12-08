package permit

import (
	"context"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	permitv1 "github.com/0utl1er-tech/phox-customer/gen/pb/permit/v1"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	"github.com/0utl1er-tech/phox-customer/internal/service/auth"
	"github.com/0utl1er-tech/phox-customer/internal/util"
	"github.com/google/uuid"
)

// CreatePermit は呼んだ人自身の Permit を作る古い RPC (画面は使っていない。
// 人に権限を付けるのは AddBookUser)。以前は確かめ無しで任意の Book に
// 任意の役割で自分を入れられた。今は AddBookUser と同じく、その Book の
// owner だけが呼べて、owner の役割は付けられない。
func (server *PermitService) CreatePermit(ctx context.Context, req *connect.Request[permitv1.CreatePermitRequest]) (*connect.Response[permitv1.CreatePermitResponse], error) {
	token, err := auth.AuthorizeUser(ctx)
	if err != nil {
		return nil, err
	}
	userID := token.Subject()

	bookID, err := util.ParseUUID("book_id", req.Msg.BookId)
	if err != nil {
		return nil, err
	}
	if err := server.requireBookOwner(ctx, bookID); err != nil {
		return nil, err
	}
	if req.Msg.Role == permitv1.Role_ROLE_OWNER {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("オーナー権限は付与できません"))
	}

	result, err := server.queries.CreatePermit(ctx, db.CreatePermitParams{
		ID:     uuid.New(),
		BookID: bookID,
		UserID: userID,
		Role:   util.ConvertProtoRoleToDBRole(req.Msg.Role),
	})
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique constraint") {
			return nil, connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("このユーザーは既にアクセス権を持っています"))
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to create permit: %w", err))
	}

	return connect.NewResponse(&permitv1.CreatePermitResponse{
		CreatedPermit: modelToProto(result),
	}), nil
}
