package authztest

import (
	"testing"

	"connectrpc.com/connect"
	contactv1 "github.com/0utl1er-tech/phox-customer/gen/pb/contact/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func hasContact(list []*contactv1.ContactWithCustomer, id string) bool {
	for _, c := range list {
		if c.Id == id {
			return true
		}
	}
	return false
}

// 穴 3: ListAllContacts は WHERE が無く、全 Book の連絡先を誰にでも返していた。
// 今は呼んだ人が権限を持つ Book の分だけ。
func TestListAllContacts_OnlyPermittedBooks(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	for name, who := range map[string]string{"owner": p.owner, "editor": p.editor, "viewer": p.viewer} {
		resp, err := e.contact.ListAllContacts(t.Context(), as(e, who, &contactv1.ListAllContactsRequest{}))
		require.NoError(t, err, name)
		assert.True(t, hasContact(resp.Msg.Contacts, p.contactID.String()), "%s は見える", name)
	}
	for name, who := range map[string]string{"staff": p.staff, "outsider": p.outsider} {
		resp, err := e.contact.ListAllContacts(t.Context(), as(e, who, &contactv1.ListAllContactsRequest{}))
		require.NoError(t, err, name)
		assert.False(t, hasContact(resp.Msg.Contacts, p.contactID.String()), "%s には見えない", name)
		assert.Empty(t, resp.Msg.Contacts, "%s はどの Book の権限も持たない", name)
	}
}

// 穴 3: ListContact はトークンの有無しか見ていなかった。
func TestListContact_RequiresViewer(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	resp, err := e.contact.ListContact(t.Context(), as(e, p.viewer, &contactv1.ListContactRequest{CustomerId: p.customerID.String()}))
	require.NoError(t, err)
	assert.Len(t, resp.Msg.Contacts, 1)

	for name, who := range map[string]string{"staff": p.staff, "outsider": p.outsider} {
		_, err := e.contact.ListContact(t.Context(), as(e, who, &contactv1.ListContactRequest{CustomerId: p.customerID.String()}))
		requireCode(t, connect.CodePermissionDenied, err, name)
	}
}

// 穴 3: CreateContact / UpdateContact / DeleteContact は Book の権限を見ていなかった。
func TestContactWrites_RequireEditor(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	for name, who := range map[string]string{"viewer": p.viewer, "staff": p.staff, "outsider": p.outsider} {
		_, err := e.contact.CreateContact(t.Context(), as(e, who, &contactv1.CreateContactRequest{
			CustomerId: p.customerID.String(), Name: "追加",
		}))
		requireCode(t, connect.CodePermissionDenied, err, "create by %s", name)

		_, err = e.contact.UpdateContact(t.Context(), as(e, who, &contactv1.UpdateContactRequest{
			Id: p.contactID.String(), Name: proto.String("書き換え"),
		}))
		requireCode(t, connect.CodePermissionDenied, err, "update by %s", name)

		_, err = e.contact.DeleteContact(t.Context(), as(e, who, &contactv1.DeleteContactRequest{Id: p.contactID.String()}))
		requireCode(t, connect.CodePermissionDenied, err, "delete by %s", name)
	}
	row, err := e.q.GetContact(t.Context(), p.contactID)
	require.NoError(t, err, "連絡先は消えていない")
	assert.NotEqual(t, "書き換え", row.Name, "連絡先は書き換わっていない")

	// 正規の使い方: editor が足す・直す・消す。
	created, err := e.contact.CreateContact(t.Context(), as(e, p.editor, &contactv1.CreateContactRequest{
		CustomerId: p.customerID.String(), Name: "追加",
	}))
	require.NoError(t, err)
	upd, err := e.contact.UpdateContact(t.Context(), as(e, p.editor, &contactv1.UpdateContactRequest{
		Id: p.contactID.String(), Name: proto.String("直した"),
	}))
	require.NoError(t, err)
	assert.Equal(t, "直した", upd.Msg.UpdatedContact.Name)
	_, err = e.contact.DeleteContact(t.Context(), as(e, p.editor, &contactv1.DeleteContactRequest{Id: created.Msg.CreatedContact.Id}))
	require.NoError(t, err)
}

// 穴 3: ImportContactWithCustomer は CSV の customer_id の Book を見ていなかった。
// 権限の無い顧客の行は失敗として数え、作らない。
func TestImportContactWithCustomer_RequiresEditor(t *testing.T) {
	e := newEnv(t)
	p := e.seed()
	csv := "customer_id,name,mail\n" + p.customerID.String() + ",取込,imp@example.com\n"

	for name, who := range map[string]string{"viewer": p.viewer, "staff": p.staff, "outsider": p.outsider} {
		resp, err := e.contact.ImportContactWithCustomer(t.Context(), as(e, who, &contactv1.ImportContactWithCustomerRequest{CsvData: csv}))
		require.NoError(t, err, name)
		assert.Equal(t, int32(0), resp.Msg.ImportedCount, name)
		assert.Equal(t, int32(1), resp.Msg.FailedCount, name)
	}
	list, err := e.q.ListContacts(t.Context(), p.customerID)
	require.NoError(t, err)
	assert.Len(t, list, 1, "連絡先は増えていない")

	resp, err := e.contact.ImportContactWithCustomer(t.Context(), as(e, p.editor, &contactv1.ImportContactWithCustomerRequest{CsvData: csv}))
	require.NoError(t, err)
	assert.Equal(t, int32(1), resp.Msg.ImportedCount)
}
