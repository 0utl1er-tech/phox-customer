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
	last, err := server.isLastOwner(ctx, target)
	if err != nil {
		return nil, err
	}
	if last {
		return nil, errLastOwner
	}

	if err := server.queries.DeletePermit(ctx, id); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&permitv1.DeletePermitResponse{
		Id: req.Msg.Id,
	}), nil
}
