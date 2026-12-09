package permit

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	permitv1 "github.com/0utl1er-tech/phox-customer/gen/pb/permit/v1"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	util "github.com/0utl1er-tech/phox-customer/internal/util"
	"github.com/jackc/pgx/v5"
)

// UpdatePermit は Permit の役割を変える。その Book の owner だけが呼べる。
// AddBookUser と同じく owner へは上げられず、最後の owner は下げられない。
func (server *PermitService) UpdatePermit(ctx context.Context, req *connect.Request[permitv1.UpdatePermitRequest]) (*connect.Response[permitv1.UpdatePermitResponse], error) {
	if req.Msg.Role == permitv1.Role_ROLE_UNSPECIFIED {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("role is required"))
	}
	id, err := util.ParseUUID("id", req.Msg.Id)
	if err != nil {
		return nil, err
	}

	target, err := server.loadPermitAsOwner(ctx, id)
	if err != nil {
		return nil, err
	}
	if req.Msg.Role == permitv1.Role_ROLE_OWNER && target.Role != db.RoleOwner {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("オーナー権限は付与できません"))
	}
	// 最後の owner の守りは SQL 1 文で行う (DeletePermit と同じ)。
	result, err := server.queries.UpdatePermitRoleKeepingOwner(ctx, db.UpdatePermitRoleKeepingOwnerParams{
		ID:      target.ID,
		NewRole: util.ConvertProtoRoleToDBRole(req.Msg.Role),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errLastOwner
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&permitv1.UpdatePermitResponse{
		UpdatedPermit: modelToProto(result),
	}), nil
}
