package permit

import (
	"context"

	"connectrpc.com/connect"
	permitv1 "github.com/0utl1er-tech/phox-customer/gen/pb/permit/v1"
	"github.com/0utl1er-tech/phox-customer/internal/util"
)

// DeletePermit は Book のアクセス権を外す。その Book の owner だけが呼べて、
// 最後の owner は外せない (Book が誰にも管理できなくなるため)。
func (server *PermitService) DeletePermit(ctx context.Context, req *connect.Request[permitv1.DeletePermitRequest]) (*connect.Response[permitv1.DeletePermitResponse], error) {
	id, err := util.ParseUUID("id", req.Msg.Id)
	if err != nil {
		return nil, err
	}

	target, err := server.loadPermitAsOwner(ctx, id)
	if err != nil {
		return nil, err
	}
	// 最後の owner の守りは SQL 1 文で行う (同時に 2 人が外し合っても
	// owner が 0 人にならないよう、owner の行を押さえてから数える)。
	n, err := server.queries.DeletePermitKeepingOwner(ctx, target.ID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if n == 0 {
		return nil, errLastOwner
	}
	return connect.NewResponse(&permitv1.DeletePermitResponse{
		Id: req.Msg.Id,
	}), nil
}
