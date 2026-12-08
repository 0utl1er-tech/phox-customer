package auth

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	"github.com/google/uuid"
	"github.com/lestrrat-go/jwx/v2/jwt"
)

// Authorizer provides authorization logic.
type Authorizer struct {
	Queries *db.Queries
}

// NewAuthorizer creates a new Authorizer.
func NewAuthorizer(queries *db.Queries) *Authorizer {
	return &Authorizer{Queries: queries}
}

// AuthorizeUser retrieves the user's token from the context.
func AuthorizeUser(ctx context.Context) (jwt.Token, error) {
	token, ok := ctx.Value(AuthorizationPayloadKey).(jwt.Token)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing authorization payload in context"))
	}
	return token, nil
}

// CheckPermission checks if a user has the required role for a specific book.
// It implements a hierarchical role check (owner > editor > viewer).
func (a *Authorizer) CheckPermission(ctx context.Context, bookID uuid.UUID, requiredRole db.Role) error {
	token, err := AuthorizeUser(ctx)
	if err != nil {
		return err
	}

	permit, err := a.Queries.GetPermitByBookIDAndUserID(ctx, db.GetPermitByBookIDAndUserIDParams{
		BookID: bookID,
		UserID: token.Subject(),
	})
	if err != nil {
		return connect.NewError(connect.CodePermissionDenied, errors.New("you do not have access to this book"))
	}

	if !roleSatisfies(permit.Role, requiredRole) {
		return connect.NewError(connect.CodePermissionDenied, errors.New("you do not have the required permission for this action"))
	}

	return nil
}

// CheckMailboxPermission mirrors CheckPermission for the Mailbox resource:
// the caller must hold a MailboxPermit whose role is >= requiredRole
// (hierarchical: owner > editor > viewer).
func (a *Authorizer) CheckMailboxPermission(ctx context.Context, mailboxID uuid.UUID, requiredRole db.Role) error {
	token, err := AuthorizeUser(ctx)
	if err != nil {
		return err
	}

	permit, err := a.Queries.GetMailboxPermitByMailboxIDAndUserID(ctx, db.GetMailboxPermitByMailboxIDAndUserIDParams{
		MailboxID: mailboxID,
		UserID:    token.Subject(),
	})
	if err != nil {
		return connect.NewError(connect.CodePermissionDenied, errors.New("you do not have access to this mailbox"))
	}

	if !roleSatisfies(permit.Role, requiredRole) {
		return connect.NewError(connect.CodePermissionDenied, errors.New("you do not have the required permission for this action"))
	}

	return nil
}

// CallerUser returns the DB User row of the authenticated caller. The
// interceptor JIT-provisions the row, so a missing row means the request did
// not come through the normal auth path.
func (a *Authorizer) CallerUser(ctx context.Context) (db.User, error) {
	token, err := AuthorizeUser(ctx)
	if err != nil {
		return db.User{}, err
	}
	u, err := a.Queries.GetUser(ctx, token.Subject())
	if err != nil {
		return db.User{}, connect.NewError(connect.CodePermissionDenied, errors.New("caller user not found"))
	}
	return u, nil
}

// RequireCompanyOwner returns the caller's User row if the caller is an owner
// of their company (User.role = owner). Company-wide settings — users,
// mailboxes — are owner-only.
func (a *Authorizer) RequireCompanyOwner(ctx context.Context) (db.User, error) {
	u, err := a.CallerUser(ctx)
	if err != nil {
		return db.User{}, err
	}
	if u.Role != db.RoleOwner {
		return db.User{}, connect.NewError(connect.CodePermissionDenied, errors.New("この操作には会社のオーナー権限が必要です"))
	}
	return u, nil
}

// CheckCustomerPermission resolves the customer's Book and checks that the
// caller holds requiredRole on it. A missing customer and a denied one both
// return PermissionDenied so that callers cannot probe for IDs.
func (a *Authorizer) CheckCustomerPermission(ctx context.Context, customerID uuid.UUID, requiredRole db.Role) error {
	if _, err := AuthorizeUser(ctx); err != nil {
		return err
	}
	bookID, err := a.Queries.GetCustomerBookID(ctx, customerID)
	if err != nil {
		return connect.NewError(connect.CodePermissionDenied, errors.New("you do not have access to this customer"))
	}
	return a.CheckPermission(ctx, bookID, requiredRole)
}

// roleSatisfies reports whether `have` meets or exceeds `required` under the
// hierarchy owner > editor > viewer.
func roleSatisfies(have, required db.Role) bool {
	switch required {
	case db.RoleOwner:
		return have == db.RoleOwner
	case db.RoleEditor:
		return have == db.RoleOwner || have == db.RoleEditor
	case db.RoleViewer:
		return have == db.RoleOwner || have == db.RoleEditor || have == db.RoleViewer
	default:
		return false
	}
}
