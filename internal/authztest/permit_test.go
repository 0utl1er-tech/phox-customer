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

// 穴 2: ImportBook はリクエストの owner_id を確かめずに信じていたので、
// 別の会社の人を owner にした Book を作れた。今は owner_id が空か本人なら
// 本人、本人以外は同じ会社の人だけ。
//
// 本人以外を指定する正規の使い方: リード投函バッチ (phox-batch、Permit を
// 持たないサービスアカウント) が人間のオペレーターを owner にして呼ぶ。
// ここが本人に固定されると GM_ の Book が人の画面に出ず、自動下書きも止まる。
func TestImportBook_OwnerID(t *testing.T) {
	e := newEnv(t)
	p := e.seed()
	csv := []byte("name,phone\n株式会社テスト,03-0000-0000\n")

	// バッチと同じ形: Permit も User 行も無いサービスアカウント (初回で JIT 作成)
	// が、同じ会社の人間を owner に指定する。
	batch := "service-account-phox-batch-" + uuid.NewString()[:8]
	resp, err := e.book.ImportBook(t.Context(), as(e, batch, &bookv1.ImportBookRequest{
		FileName: "GM_authz_test.csv", FileContent: csv, OwnerId: p.staff,
	}))
	require.NoError(t, err)
	bookID, err := uuid.Parse(resp.Msg.BookId)
	require.NoError(t, err)
	role, err := e.q.CheckUserRoleForBook(t.Context(), db.CheckUserRoleForBookParams{BookID: bookID, UserID: p.staff})
	require.NoError(t, err)
	assert.Equal(t, db.RoleOwner, role, "owner_id に書いた同じ会社の人が owner")
	_, err = e.q.CheckUserRoleForBook(t.Context(), db.CheckUserRoleForBookParams{BookID: bookID, UserID: batch})
	assert.Error(t, err, "バッチ自身には権限が付かない (以前と同じ)")

	// 画面と MCP は owner_id に自分の sub を送る。
	resp, err = e.book.ImportBook(t.Context(), as(e, p.staff, &bookv1.ImportBookRequest{
		FileName: "authz-import2.csv", FileContent: csv, OwnerId: p.staff,
	}))
	require.NoError(t, err)
	bookID, _ = uuid.Parse(resp.Msg.BookId)
	role, err = e.q.CheckUserRoleForBook(t.Context(), db.CheckUserRoleForBookParams{BookID: bookID, UserID: p.staff})
	require.NoError(t, err)
	assert.Equal(t, db.RoleOwner, role)

	// 空なら本人。
	resp, err = e.book.ImportBook(t.Context(), as(e, p.staff, &bookv1.ImportBookRequest{
		FileName: "authz-import3.csv", FileContent: csv,
	}))
	require.NoError(t, err)
	bookID, _ = uuid.Parse(resp.Msg.BookId)
	role, err = e.q.CheckUserRoleForBook(t.Context(), db.CheckUserRoleForBookParams{BookID: bookID, UserID: p.staff})
	require.NoError(t, err)
	assert.Equal(t, db.RoleOwner, role)

	// 別の会社の人・居ない人は断る (どちらも同じ返事)。
	_, err = e.book.ImportBook(t.Context(), as(e, p.staff, &bookv1.ImportBookRequest{
		FileName: "authz-x.csv", FileContent: csv, OwnerId: p.outsider,
	}))
	requireCode(t, connect.CodeInvalidArgument, err, "別の会社の人を owner にできない")
	_, err = e.book.ImportBook(t.Context(), as(e, p.staff, &bookv1.ImportBookRequest{
		FileName: "authz-y.csv", FileContent: csv, OwnerId: "no-such-user-" + uuid.NewString(),
	}))
	requireCode(t, connect.CodeInvalidArgument, err, "居ない人を owner にできない")
}
