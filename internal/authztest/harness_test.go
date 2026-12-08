// Package authztest は権限の確かめを「入口から」試す結合テスト。
//
// 本物の auth.Interceptor (JWKS で JWT を検証し、User 行を JIT 作成する) を
// 通した Connect ハンドラを httptest で立て、手元で作った RSA 鍵で署名した
// トークンを Authorization ヘッダーに載せて HTTP 越しに呼ぶ。サービス層を
// 直接呼ぶテストと違い、interceptor・ハンドラ登録・エラーコードの変換まで
// 本番と同じ経路を通る。
//
// 回し方 (他のテストと同じ。DB が無ければ skip):
//
//	TEST_DB_SOURCE=postgresql://root@127.0.0.1:<port>/postgres?sslmode=disable \
//	  go test ./internal/authztest/
//
// 登場人物 (seed):
//
//	owner    … Book の owner (会社の役割も owner)
//	editor   … Book の editor
//	viewer   … Book の viewer
//	staff    … 同じ会社の社員、Book の権限なし
//	outsider … 別の会社の人
package authztest

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/0utl1er-tech/phox-customer/gen/pb/book/v1/bookv1connect"
	"github.com/0utl1er-tech/phox-customer/gen/pb/contact/v1/contactv1connect"
	"github.com/0utl1er-tech/phox-customer/gen/pb/mailbox/v1/mailboxv1connect"
	"github.com/0utl1er-tech/phox-customer/gen/pb/permit/v1/permitv1connect"
	"github.com/0utl1er-tech/phox-customer/gen/pb/user/v1/userv1connect"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	"github.com/0utl1er-tech/phox-customer/internal/crypto"
	"github.com/0utl1er-tech/phox-customer/internal/service/auth"
	"github.com/0utl1er-tech/phox-customer/internal/service/book"
	"github.com/0utl1er-tech/phox-customer/internal/service/contact"
	"github.com/0utl1er-tech/phox-customer/internal/service/mailbox"
	"github.com/0utl1er-tech/phox-customer/internal/service/permit"
	"github.com/0utl1er-tech/phox-customer/internal/service/user"
	"github.com/0utl1er-tech/phox-customer/internal/testutil"
	"github.com/0utl1er-tech/phox-customer/internal/util"
	"github.com/0utl1er-tech/phox-customer/internal/zoom"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/lestrrat-go/jwx/v2/jwt"
	"github.com/stretchr/testify/require"
)

const (
	testIssuer   = "https://issuer.authztest.invalid/realms/phox"
	testAudience = "phox-customer"
	// testKeyB64 はテスト専用の 32 byte 鍵 (メールボックス暗号・SSE 券の元)。
	testKeyB64 = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
)

type env struct {
	t         *testing.T
	pool      *pgxpool.Pool
	q         *db.Queries
	srv       *httptest.Server
	signKey   jwk.Key
	companyID uuid.UUID
	sseHub    *zoom.SSEHub

	contact contactv1connect.ContactServiceClient
	permit  permitv1connect.PermitServiceClient
	user    userv1connect.UserServiceClient
	book    bookv1connect.BookServiceClient
	mailbox mailboxv1connect.MailboxServiceClient
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool, q := testutil.SetupTestDB(t)
	e := &env{t: t, pool: pool, q: q, companyID: testutil.TestCompanyID(t, q)}

	// JWKS: テストごとに RSA 鍵を作り、公開鍵だけを配る。
	raw, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	priv, err := jwk.FromRaw(raw)
	require.NoError(t, err)
	require.NoError(t, priv.Set(jwk.KeyIDKey, "authztest"))
	require.NoError(t, priv.Set(jwk.AlgorithmKey, jwa.RS256))
	pub, err := priv.PublicKey()
	require.NoError(t, err)
	set := jwk.NewSet()
	require.NoError(t, set.AddKey(pub))
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(set)
	}))
	t.Cleanup(jwks.Close)
	e.signKey = priv

	cfg := util.Config{JWTJwksURL: jwks.URL, JWTIssuerURL: testIssuer, JWTProjectID: testAudience}
	ic := auth.NewAuthInterceptor(context.Background(), q, cfg, e.companyID)
	opts := connect.WithInterceptors(ic)

	cipher, err := crypto.NewCipherFromBase64(testKeyB64)
	require.NoError(t, err)
	ticketer, err := zoom.NewSSETicketerFromKey(testKeyB64)
	require.NoError(t, err)
	e.sseHub = zoom.NewSSEHub().WithTicketer(ticketer)

	// main.go と同じ登録の仕方。
	mux := http.NewServeMux()
	mux.Handle(contactv1connect.NewContactServiceHandler(contact.NewContactService(q), opts))
	mux.Handle(permitv1connect.NewPermitServiceHandler(permit.NewPermitService(q), opts))
	mux.Handle(userv1connect.NewUserServiceHandler(user.NewUserService(q, nil, pool), opts))
	mux.Handle(bookv1connect.NewBookServiceHandler(book.NewBookService(q, nil), opts))
	mux.Handle(mailboxv1connect.NewMailboxServiceHandler(mailbox.NewMailboxService(q, cipher, nil), opts))
	mux.Handle("POST /sse/calls/ticket", zoom.SSETicketHandler(ic, ticketer))
	mux.Handle("/sse/calls", e.sseHub)
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)

	hc := e.srv.Client()
	e.contact = contactv1connect.NewContactServiceClient(hc, e.srv.URL)
	e.permit = permitv1connect.NewPermitServiceClient(hc, e.srv.URL)
	e.user = userv1connect.NewUserServiceClient(hc, e.srv.URL)
	e.book = bookv1connect.NewBookServiceClient(hc, e.srv.URL)
	e.mailbox = mailboxv1connect.NewMailboxServiceClient(hc, e.srv.URL)
	return e
}

// bearer は sub 本人の署名済みトークン (Authorization ヘッダーの値) を返す。
func (e *env) bearer(sub string) string {
	e.t.Helper()
	tok, err := jwt.NewBuilder().
		Issuer(testIssuer).
		Audience([]string{testAudience}).
		Subject(sub).
		IssuedAt(time.Now()).
		Expiration(time.Now().Add(time.Hour)).
		Claim("email", sub+"@authztest.invalid").
		Claim("name", sub).
		Build()
	require.NoError(e.t, err)
	signed, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256, e.signKey))
	require.NoError(e.t, err)
	return "Bearer " + string(signed)
}

// as は sub 本人として送る Connect リクエストを作る。
func as[T any](e *env, sub string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", e.bearer(sub))
	return req
}

// people は 1 冊の Book を囲む登場人物と、その Book の顧客・連絡先。
type people struct {
	owner, editor, viewer, staff, outsider  string
	bookID, customerID, contactID           uuid.UUID
	ownerPermit, editorPermit, viewerPermit uuid.UUID
	outsiderCompany                         uuid.UUID
}

func (e *env) seed() people {
	t := e.t
	t.Helper()
	ctx := context.Background()
	n := uuid.NewString()[:8]
	p := people{
		owner:    "az-owner-" + n,
		editor:   "az-editor-" + n,
		viewer:   "az-viewer-" + n,
		staff:    "az-staff-" + n,
		outsider: "az-outsider-" + n,
	}
	for _, id := range []string{p.owner, p.editor, p.viewer, p.staff} {
		testutil.TestUser(t, e.q, id, e.companyID)
	}
	testutil.SetUserRole(t, e.pool, p.owner, db.RoleOwner)
	p.outsiderCompany = testutil.TestCompany(t, e.q)
	testutil.TestUser(t, e.q, p.outsider, p.outsiderCompany)

	b := testutil.TestBook(t, e.q, p.owner)
	p.bookID = b.ID
	permits, err := e.q.ListPermits(ctx, b.ID)
	require.NoError(t, err)
	p.ownerPermit = permits[0].ID
	p.editorPermit = e.grant(b.ID, p.editor, db.RoleEditor)
	p.viewerPermit = e.grant(b.ID, p.viewer, db.RoleViewer)

	c := testutil.TestCustomer(t, e.q, b.ID)
	p.customerID = c.ID
	ct, err := e.q.CreateContact(ctx, db.CreateContactParams{
		ID: uuid.New(), CustomerID: c.ID, Name: "担当 " + n, Mail: "tanto-" + n + "@example.com",
	})
	require.NoError(t, err)
	p.contactID = ct.ID
	return p
}

func (e *env) grant(bookID uuid.UUID, userID string, role db.Role) uuid.UUID {
	e.t.Helper()
	pm, err := e.q.CreatePermit(context.Background(), db.CreatePermitParams{
		ID: uuid.New(), BookID: bookID, UserID: userID, Role: role,
	})
	require.NoError(e.t, err)
	return pm.ID
}

// requireCode は err が connect のエラーで、コードが want であることを確かめる。
func requireCode(t *testing.T, want connect.Code, err error, msgAndArgs ...any) {
	t.Helper()
	require.Error(t, err, msgAndArgs...)
	require.Equal(t, want, connect.CodeOf(err), msgAndArgs...)
}
