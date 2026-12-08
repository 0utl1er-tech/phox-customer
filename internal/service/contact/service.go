package contact

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	"github.com/0utl1er-tech/phox-customer/internal/service/auth"
	"github.com/google/uuid"
)

// ContactService は顧客の連絡先 (Contact) を扱う。権限は顧客の属する Book の
// Permit で決まる (読むのは viewer 以上、書くのは editor 以上)。
type ContactService struct {
	queries    *db.Queries
	authorizer *auth.Authorizer
}

func NewContactService(queries *db.Queries) *ContactService {
	return &ContactService{queries: queries, authorizer: auth.NewAuthorizer(queries)}
}

// authorizeContact は連絡先 id → 顧客 → Book をたどって権限を確かめ、
// 連絡先の行を返す。無い連絡先も権限の無い連絡先も同じ PermissionDenied。
func (s *ContactService) authorizeContact(ctx context.Context, id uuid.UUID, role db.Role) (db.Contact, error) {
	if _, err := auth.AuthorizeUser(ctx); err != nil {
		return db.Contact{}, err
	}
	c, err := s.queries.GetContact(ctx, id)
	if err != nil {
		return db.Contact{}, connect.NewError(connect.CodePermissionDenied, errors.New("you do not have access to this contact"))
	}
	if err := s.authorizer.CheckCustomerPermission(ctx, c.CustomerID, role); err != nil {
		return db.Contact{}, err
	}
	return c, nil
}
