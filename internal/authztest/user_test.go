package authztest

import (
	"testing"

	"connectrpc.com/connect"
	userv1 "github.com/0utl1er-tech/phox-customer/gen/pb/user/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// 穴 1: UpdateUser がリクエストの company_id を本人の User に書いていた。
// 別の会社の ID を送れば、その会社のメンバー・メールボックス・キャンペーン
// 側へ自分を移せた。今は company_id を無視し、名前だけ変わる。
func TestUpdateUser_IgnoresCompanyID(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	resp, err := e.user.UpdateUser(t.Context(), as(e, p.staff, &userv1.UpdateUserRequest{
		Name:      proto.String("改名した社員"),
		CompanyId: proto.String(p.outsiderCompany.String()),
	}))
	require.NoError(t, err, "名前の変更 (画面の正規の使い方) は通る")
	assert.Equal(t, "改名した社員", resp.Msg.User.Name)
	assert.Equal(t, e.companyID.String(), resp.Msg.User.Company.Id, "会社は変わらない")

	row, err := e.q.GetUser(t.Context(), p.staff)
	require.NoError(t, err)
	assert.Equal(t, e.companyID, row.CompanyID, "DB の会社も変わらない")
}

// 穴 1: CreateUser もリクエストの company_id で行を作っていた。
// 今は会社を選べない (行は interceptor の JIT で作られる)。
func TestCreateUser_CannotChooseCompany(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	_, err := e.user.CreateUser(t.Context(), as(e, p.staff, &userv1.CreateUserRequest{
		Name: "x", CompanyId: p.outsiderCompany.String(),
	}))
	requireCode(t, connect.CodeAlreadyExists, err)
	row, err := e.q.GetUser(t.Context(), p.staff)
	require.NoError(t, err)
	assert.Equal(t, e.companyID, row.CompanyID)
}

// 穴 5: CreateCompanyUser / AddCompanyUser は owner かどうかを見ていなかった。
func TestCompanyUserAdmin_OwnerOnly(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	// 社員は Keycloak にアカウントを作れない (owner 確認は Keycloak より先)。
	_, err := e.user.CreateCompanyUser(t.Context(), as(e, p.staff, &userv1.CreateCompanyUserRequest{
		Email: "new@authztest.invalid", Password: "secret-123", Name: "新人",
	}))
	requireCode(t, connect.CodePermissionDenied, err, "staff must not create users")

	// 社員は既存の Keycloak ユーザーを会社に足せない。
	newID := "az-added-" + uuid.NewString()[:8]
	_, err = e.user.AddCompanyUser(t.Context(), as(e, p.staff, &userv1.AddCompanyUserRequest{
		UserId: newID, Name: "足された人",
	}))
	requireCode(t, connect.CodePermissionDenied, err, "staff must not add users")
	_, err = e.q.GetUser(t.Context(), newID)
	assert.Error(t, err, "行は作られていない")

	// 別の会社の人も同じ。
	_, err = e.user.AddCompanyUser(t.Context(), as(e, p.outsider, &userv1.AddCompanyUserRequest{
		UserId: newID, Name: "足された人",
	}))
	requireCode(t, connect.CodePermissionDenied, err)

	// 会社の owner は足せる (正規の使い方)。
	resp, err := e.user.AddCompanyUser(t.Context(), as(e, p.owner, &userv1.AddCompanyUserRequest{
		UserId: newID, Name: "足された人",
	}))
	require.NoError(t, err)
	assert.Equal(t, e.companyID.String(), resp.Msg.User.Company.Id)
}

// 穴 7: GetUser はどの ID でも会社名を返していた。今は同じ会社の人だけ。
func TestGetUser_SameCompanyOnly(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	resp, err := e.user.GetUser(t.Context(), as(e, p.staff, &userv1.GetUserRequest{Id: p.owner}))
	require.NoError(t, err, "同じ会社の人は見える")
	assert.Equal(t, p.owner, resp.Msg.User.Id)

	_, err = e.user.GetUser(t.Context(), as(e, p.outsider, &userv1.GetUserRequest{Id: p.owner}))
	requireCode(t, connect.CodeNotFound, err, "別の会社の人からは見えない")

	_, err = e.user.GetUser(t.Context(), as(e, p.owner, &userv1.GetUserRequest{Id: p.outsider}))
	requireCode(t, connect.CodeNotFound, err, "別の会社の人は見えない")
}

// 認証無しはどれも入口で断られる (interceptor が効いていることの確認)。
func TestUserService_RequiresToken(t *testing.T) {
	e := newEnv(t)
	_, err := e.user.GetMe(t.Context(), connect.NewRequest(&userv1.GetMeRequest{}))
	requireCode(t, connect.CodeUnauthenticated, err)
}
