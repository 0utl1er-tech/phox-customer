package permit

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	"github.com/0utl1er-tech/phox-customer/internal/service/auth"
	"github.com/google/uuid"
)

// requireBookOwner は呼んだ人がその Book の owner かを確かめる。
// AddBookUser と同じ規則 (Permit を触れるのは Book の owner だけ)。
func (server *PermitService) requireBookOwner(ctx context.Context, bookID uuid.UUID) error {
	token, err := auth.AuthorizeUser(ctx)
	if err != nil {
		return err
	}
	role, err := server.queries.CheckUserRoleForBook(ctx, db.CheckUserRoleForBookParams{
		BookID: bookID,
		UserID: token.Subject(),
	})
	if err != nil {
		return connect.NewError(connect.CodePermissionDenied, fmt.Errorf("このブックにアクセスする権限がありません"))
	}
	if role != db.RoleOwner {
		return connect.NewError(connect.CodePermissionDenied, fmt.Errorf("アクセス権を変更するにはオーナー権限が必要です"))
	}
	return nil
}

// loadPermitAsOwner は permit id の行を引き、その Book の owner であることを
// 確かめてから返す。無い permit も権限が無い permit も PermissionDenied。
func (server *PermitService) loadPermitAsOwner(ctx context.Context, id uuid.UUID) (db.Permit, error) {
	if _, err := auth.AuthorizeUser(ctx); err != nil {
		return db.Permit{}, err
	}
	p, err := server.queries.GetPermit(ctx, id)
	if err != nil {
		return db.Permit{}, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("このブックにアクセスする権限がありません"))
	}
	if err := server.requireBookOwner(ctx, p.BookID); err != nil {
		return db.Permit{}, err
	}
	return p, nil
}

// errLastOwner は Book から owner が居なくなる変更を断るときのエラー。
var errLastOwner = connect.NewError(connect.CodeFailedPrecondition, errors.New("最後のオーナーの権限は外せません"))

// isLastOwner は p が owner で、その Book の owner が p しか居ないかを返す。
func (server *PermitService) isLastOwner(ctx context.Context, p db.Permit) (bool, error) {
	if p.Role != db.RoleOwner {
		return false, nil
	}
	permits, err := server.queries.ListPermits(ctx, p.BookID)
	if err != nil {
		return false, connect.NewError(connect.CodeInternal, fmt.Errorf("list permits: %w", err))
	}
	owners := 0
	for _, q := range permits {
		if q.Role == db.RoleOwner {
			owners++
		}
	}
	return owners <= 1, nil
}
