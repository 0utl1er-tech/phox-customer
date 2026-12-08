package authztest

import (
	"testing"

	"connectrpc.com/connect"
	bookv1 "github.com/0utl1er-tech/phox-customer/gen/pb/book/v1"
	permitv1 "github.com/0utl1er-tech/phox-customer/gen/pb/permit/v1"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 穴 2: CreatePermit は確かめ無しで任意の Book に自分の権限を作れた
// (権限の無い社員・別の会社の人が自分を owner にできた)。
func TestCreatePermit_OnlyBookOwner(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	for name, who := range map[string]string{"staff": p.staff, "outsider": p.outsider, "viewer": p.viewer, "editor": p.editor} {
		_, err := e.permit.CreatePermit(t.Context(), as(e, who, &permitv1.CreatePermitRequest{
			BookId: p.bookID.String(), Role: permitv1.Role_ROLE_OWNER,
		}))
		requireCode(t, connect.CodePermissionDenied, err, name)
	}
	role, err := e.q.CheckUserRoleForBook(t.Context(), db.CheckUserRoleForBookParams{BookID: p.bookID, UserID: p.staff})
	assert.Error(t, err, "staff に権限は付いていない (got %v)", role)
	role, err = e.q.CheckUserRoleForBook(t.Context(), db.CheckUserRoleForBookParams{BookID: p.bookID, UserID: p.viewer})
	require.NoError(t, err)
	assert.Equal(t, db.RoleViewer, role, "viewer は viewer のまま")
}

// 穴 2: UpdatePermit は確かめ無しで任意の Permit の役割を変えられた。
func TestUpdatePermit_OnlyBookOwner(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	// viewer が自分を owner に上げる / editor が viewer を editor に上げる。
	_, err := e.permit.UpdatePermit(t.Context(), as(e, p.viewer, &permitv1.UpdatePermitRequest{
		Id: p.viewerPermit.String(), Role: permitv1.Role_ROLE_OWNER,
	}))
	requireCode(t, connect.CodePermissionDenied, err, "viewer self-promotion")
	_, err = e.permit.UpdatePermit(t.Context(), as(e, p.editor, &permitv1.UpdatePermitRequest{
		Id: p.viewerPermit.String(), Role: permitv1.Role_ROLE_EDITOR,
	}))
	requireCode(t, connect.CodePermissionDenied, err, "editor is not owner")
	// 別の会社の人が owner を viewer に下げる。
	_, err = e.permit.UpdatePermit(t.Context(), as(e, p.outsider, &permitv1.UpdatePermitRequest{
		Id: p.ownerPermit.String(), Role: permitv1.Role_ROLE_VIEWER,
	}))
	requireCode(t, connect.CodePermissionDenied, err, "outsider")

	// owner でも owner へは上げられない (AddBookUser と同じ規則)。
	_, err = e.permit.UpdatePermit(t.Context(), as(e, p.owner, &permitv1.UpdatePermitRequest{
		Id: p.viewerPermit.String(), Role: permitv1.Role_ROLE_OWNER,
	}))
	requireCode(t, connect.CodeInvalidArgument, err)
	// 最後の owner は下げられない。
	_, err = e.permit.UpdatePermit(t.Context(), as(e, p.owner, &permitv1.UpdatePermitRequest{
		Id: p.ownerPermit.String(), Role: permitv1.Role_ROLE_VIEWER,
	}))
	requireCode(t, connect.CodeFailedPrecondition, err)

	// 正規の使い方: owner が viewer を editor にする。
	resp, err := e.permit.UpdatePermit(t.Context(), as(e, p.owner, &permitv1.UpdatePermitRequest{
		Id: p.viewerPermit.String(), Role: permitv1.Role_ROLE_EDITOR,
	}))
	require.NoError(t, err)
	assert.Equal(t, permitv1.Role_ROLE_EDITOR, resp.Msg.UpdatedPermit.Role)
}

// 穴 2: DeletePermit は確かめ無しで任意の Permit を消せた (owner を消して
// Book を乗っ取る / 誰も管理できなくする)。
func TestDeletePermit_OnlyBookOwner(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	for name, who := range map[string]string{"staff": p.staff, "outsider": p.outsider, "editor": p.editor} {
		_, err := e.permit.DeletePermit(t.Context(), as(e, who, &permitv1.DeletePermitRequest{Id: p.ownerPermit.String()}))
		requireCode(t, connect.CodePermissionDenied, err, name)
	}
	// 無い permit も同じ返事 (ID を探れない)。
	_, err := e.permit.DeletePermit(t.Context(), as(e, p.staff, &permitv1.DeletePermitRequest{Id: uuid.NewString()}))
	requireCode(t, connect.CodePermissionDenied, err)

	// 最後の owner は外せない。
	_, err = e.permit.DeletePermit(t.Context(), as(e, p.owner, &permitv1.DeletePermitRequest{Id: p.ownerPermit.String()}))
	requireCode(t, connect.CodeFailedPrecondition, err)

	// 正規の使い方: owner が viewer の権限を外す (画面の「アクセス権を削除」)。
	_, err = e.permit.DeletePermit(t.Context(), as(e, p.owner, &permitv1.DeletePermitRequest{Id: p.viewerPermit.String()}))
	require.NoError(t, err)
	_, err = e.q.GetPermit(t.Context(), p.viewerPermit)
	assert.Error(t, err, "消えている")
	_, err = e.q.GetPermit(t.Context(), p.ownerPermit)
	assert.NoError(t, err, "owner は残っている")
}

// 正規の使い方: owner が同じ会社の社員を Book に足す (既存の AddBookUser が壊れていない)。
func TestAddBookUser_StillWorks(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	resp, err := e.permit.AddBookUser(t.Context(), as(e, p.owner, &permitv1.AddBookUserRequest{
		BookId: p.bookID.String(), UserId: p.staff, Role: permitv1.Role_ROLE_EDITOR,
	}))
	require.NoError(t, err)
	assert.Equal(t, permitv1.Role_ROLE_EDITOR, resp.Msg.Permit.Role)

	_, err = e.permit.AddBookUser(t.Context(), as(e, p.editor, &permitv1.AddBookUserRequest{
		BookId: p.bookID.String(), UserId: p.staff, Role: permitv1.Role_ROLE_VIEWER,
	}))
	requireCode(t, connect.CodePermissionDenied, err)
}

// 穴 2: ImportBook はリクエストの owner_id で owner を決めていた。
// 今は owner_id を無視し、常にトークンの本人が owner になる。
func TestImportBook_OwnerIsCaller(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	resp, err := e.book.ImportBook(t.Context(), as(e, p.staff, &bookv1.ImportBookRequest{
		FileName:    "authz-import.csv",
		FileContent: []byte("name,phone\n株式会社テスト,03-0000-0000\n"),
		OwnerId:     p.owner, // 他人を owner に指定しても無視される
	}))
	require.NoError(t, err)
	bookID, err := uuid.Parse(resp.Msg.BookId)
	require.NoError(t, err)

	role, err := e.q.CheckUserRoleForBook(t.Context(), db.CheckUserRoleForBookParams{BookID: bookID, UserID: p.staff})
	require.NoError(t, err)
	assert.Equal(t, db.RoleOwner, role, "取り込んだ本人が owner")
	_, err = e.q.CheckUserRoleForBook(t.Context(), db.CheckUserRoleForBookParams{BookID: bookID, UserID: p.owner})
	assert.Error(t, err, "owner_id に書いた人には権限が付かない")

	// 画面は今 owner_id に自分の sub を送っている。そのままで通る。
	_, err = e.book.ImportBook(t.Context(), as(e, p.staff, &bookv1.ImportBookRequest{
		FileName: "authz-import2.csv", FileContent: []byte("name\nA\n"), OwnerId: p.staff,
	}))
	require.NoError(t, err)
}
