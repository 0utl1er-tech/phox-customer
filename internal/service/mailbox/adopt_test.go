package mailbox

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	mailboxv1 "github.com/0utl1er-tech/phox-customer/gen/pb/mailbox/v1"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	"github.com/0utl1er-tech/phox-customer/internal/crypto"
	"github.com/0utl1er-tech/phox-customer/internal/mailu"
	"github.com/0utl1er-tech/phox-customer/internal/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const adoptKeyB64 = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

// fakeProvisioner は mailu 操作を記録するテスト用フェイク。
type fakeProvisioner struct {
	createErr error
	created   []string
	setPw     []string
	deleted   []string
}

func (f *fakeProvisioner) CreateUser(_ context.Context, email, _, _ string) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.created = append(f.created, email)
	return nil
}
func (f *fakeProvisioner) SetPassword(_ context.Context, email, _ string) error {
	f.setPw = append(f.setPw, email)
	return nil
}
func (f *fakeProvisioner) DeleteUser(_ context.Context, email string) error {
	f.deleted = append(f.deleted, email)
	return nil
}

func newSvcWithProvisioner(t *testing.T, p mailuProvisioner) (*MailboxService, string) {
	t.Helper()
	pool, q := testutil.SetupTestDB(t)
	cid := testutil.TestCompanyID(t, q)
	owner := testutil.TestUser(t, q, "adopt-owner-"+uuid.NewString(), cid)
	testutil.SetUserRole(t, pool, owner.ID, db.RoleOwner)
	cipher, err := crypto.NewCipherFromBase64(adoptKeyB64)
	require.NoError(t, err)
	svc := NewMailboxService(q, cipher, nil)
	svc.provisioner = p // 白箱テスト: フェイクを注入
	return svc, owner.ID
}

// fakeVerifier は IMAP LOGIN の確かめを記録するテスト用フェイク。
// password と一致した時だけ通す。err を入れるとつながらない扱い。
type fakeVerifier struct {
	password string
	err      error
	calls    []string // username
}

func (f *fakeVerifier) verify(_ context.Context, username, password string) error {
	f.calls = append(f.calls, username)
	if f.err != nil {
		return f.err
	}
	if password != f.password {
		return ErrLoginRejected
	}
	return nil
}

// mailu に既に存在するアドレス (409) は、今のパスワードが入力された時だけ
// 登録する。mailu 側のパスワードは変えない (以前は SetPassword で上書きして
// 引き取っていた = 既存の箱の乗っ取り)。パスワードは IMAP LOGIN 1 回で確かめる。
func TestCreateMailbox_RegistersExistingMailuAccountWithoutPasswordChange(t *testing.T) {
	fp := &fakeProvisioner{createErr: mailu.ErrConflict}
	svc, ownerID := newSvcWithProvisioner(t, fp)
	fv := &fakeVerifier{password: "existing-pw"}
	svc.WithLoginVerifier(fv.verify)
	ctx := testutil.AuthContext(t, ownerID, "owner@test.com")
	addr := "info-" + uuid.NewString() + "@0utl1er.tech"

	resp, err := svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{
		Address: addr, Password: "existing-pw", DisplayName: "営業窓口",
	}))
	require.NoError(t, err, "今のパスワードを添えた既存アカウントは登録できる")
	require.NotEmpty(t, resp.Msg.Mailbox.Id)

	assert.Empty(t, fp.setPw, "既存アカウントのパスワードは変えない")
	assert.Empty(t, fp.created, "既存なので CreateUser は成功していない")
	assert.Empty(t, fp.deleted, "既存アカウントは削除しない")
	assert.Len(t, fv.calls, 1, "ログインの確かめは 1 回だけ")

	// DB に登録され、パスワードは暗号化されている。
	mbID, _ := uuid.Parse(resp.Msg.Mailbox.Id)
	row, err := svc.queries.GetMailbox(ctx, mbID)
	require.NoError(t, err)
	assert.NotContains(t, string(row.PasswordEnc), "existing-pw")
	assert.NotEmpty(t, row.PasswordEnc)
}

// パスワード無し (自動生成) で既存アドレスを指定したら断る。黙って引き取らない。
func TestCreateMailbox_RefusesExistingMailuAccountWithoutPassword(t *testing.T) {
	fp := &fakeProvisioner{createErr: mailu.ErrConflict}
	svc, ownerID := newSvcWithProvisioner(t, fp)
	ctx := testutil.AuthContext(t, ownerID, "owner@test.com")

	_, err := svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{
		Address: "joe-" + uuid.NewString() + "@0utl1er.tech", Password: "",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	assert.Empty(t, fp.setPw, "既存アカウントのパスワードを上書きしてはいけない")
}

// 会社の owner でない社員はメールボックスを作れない (mailu にも触らない)。
func TestCreateMailbox_RequiresCompanyOwner(t *testing.T) {
	fp := &fakeProvisioner{createErr: mailu.ErrConflict}
	svc, _ := newSvcWithProvisioner(t, fp)
	_, q := testutil.SetupTestDB(t)
	staff := testutil.TestUser(t, q, "mb-staff-"+uuid.NewString(), testutil.TestCompanyID(t, q))
	ctx := testutil.AuthContext(t, staff.ID, "staff@test.com")

	_, err := svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{
		Address: "joe-" + uuid.NewString() + "@0utl1er.tech", Password: "guess",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Empty(t, fp.setPw)
	assert.Empty(t, fp.created)
}

// 新規作成 (409 でない) 時は CreateUser のみ、SetPassword は呼ばない。
func TestCreateMailbox_CreatesNewMailuAccount(t *testing.T) {
	fp := &fakeProvisioner{}
	svc, ownerID := newSvcWithProvisioner(t, fp)
	ctx := testutil.AuthContext(t, ownerID, "owner@test.com")
	addr := "new-" + uuid.NewString() + "@0utl1er.tech"

	_, err := svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{
		Address: addr, Password: "", DisplayName: "新規",
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{addr}, fp.created, "新規は CreateUser で作る")
	assert.Empty(t, fp.setPw, "新規作成では SetPassword しない")
}

// 既にあるアドレスに違うパスワードを入れたら登録しない。DB にも残さない
// (違うまま登録すると取り込み worker が失敗ログインを繰り返す)。
func TestCreateMailbox_ExistingAccountWrongPasswordRefused(t *testing.T) {
	fp := &fakeProvisioner{createErr: mailu.ErrConflict}
	svc, ownerID := newSvcWithProvisioner(t, fp)
	fv := &fakeVerifier{password: "right"}
	svc.WithLoginVerifier(fv.verify)
	ctx := testutil.AuthContext(t, ownerID, "owner@test.com")
	addr := "joe-" + uuid.NewString() + "@0utl1er.tech"

	_, err := svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{
		Address: addr, Password: "guess",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.NotContains(t, err.Error(), "guess", "パスワードをエラー文に出さない")
	assert.Empty(t, fp.setPw)
	all, lerr := svc.queries.ListAllActiveMailboxes(ctx)
	require.NoError(t, lerr)
	for _, mb := range all {
		assert.NotEqual(t, addr, mb.Address, "登録されていない")
	}

	// 4 回目以降は回数制限 (メールサーバーへ失敗ログインを打ち続けない)。
	for i := 0; i < 2; i++ {
		_, err = svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{Address: addr, Password: "guess"}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	}
	_, err = svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{Address: addr, Password: "right"}))
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	assert.Len(t, fv.calls, 3, "IMAP LOGIN は 3 回まで")
}

// メールサーバーにつながらない時は Unavailable (パスワード違いとは区別)。
// 確かめる手段が無い時は既存アカウントを登録しない。
func TestCreateMailbox_ExistingAccountCannotVerify(t *testing.T) {
	fp := &fakeProvisioner{createErr: mailu.ErrConflict}
	svc, ownerID := newSvcWithProvisioner(t, fp)
	ctx := testutil.AuthContext(t, ownerID, "owner@test.com")

	_, err := svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{
		Address: "a-" + uuid.NewString() + "@0utl1er.tech", Password: "pw",
	}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "確かめる手段が無い")

	svc.WithLoginVerifier((&fakeVerifier{err: errors.New("dial tcp: connection refused")}).verify)
	_, err = svc.CreateMailbox(ctx, connect.NewRequest(&mailboxv1.CreateMailboxRequest{
		Address: "b-" + uuid.NewString() + "@0utl1er.tech", Password: "pw",
	}))
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
}
