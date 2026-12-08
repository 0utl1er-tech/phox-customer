package zoom

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/0utl1er-tech/phox-customer/internal/crypto"
	"github.com/0utl1er-tech/phox-customer/internal/service/auth"
	"github.com/rs/zerolog/log"
)

// ── /sse/calls の認証 (2026-12 権限の穴ふさぎ) ─────────────────────────
//
// 以前の /sse/calls は認証無しで `?email=` を付けるだけで購読でき、誰でも
// 着信の通知 (相手の電話番号・名前) を受け取れた。
//
// ブラウザの EventSource はヘッダーを付けられないので、Bearer トークンを
// 直接は渡せない。そこで録音再生 (署名付き URL) と同じ考え方で、
//
//  1. 画面は Authorization: Bearer 付きで POST /sse/calls/ticket を呼び、
//     短命の券 (ticket) を受け取る
//  2. GET /sse/calls?ticket=... で購読する
//
// 券は AES-GCM で封をした {用途, sub, email, 期限}。サーバーに状態を
// 持たないので replicas > 1 でもどの pod でも検証できる。購読する宛先は
// 券の中の email (= トークンの本人) で決まり、query の email は無視する。

// sseTicketTTL は券の有効期限。接続を張る時にだけ見るので短くてよい。
// EventSource が自動再接続すると同じ URL (= 古い券) で来るので、画面は
// エラー時に券を取り直して張り直す必要がある。
var sseTicketTTL = 2 * time.Minute

const sseTicketPurpose = "phox/sse-calls/v1"

// errBadTicket は券が無い・壊れている・期限切れ・用途違いのとき。
var errBadTicket = errors.New("invalid or expired ticket")

type sseTicketBody struct {
	Purpose string `json:"p"`
	Sub     string `json:"sub"`
	Email   string `json:"email"`
	Exp     int64  `json:"exp"`
}

// SSETicketer は /sse/calls 用の券を発行・検証する。
type SSETicketer struct {
	cipher *crypto.Cipher
	now    func() time.Time
}

// NewSSETicketerFromKey は既存の 32 byte 鍵 (GCAL_TOKEN_KEY) から
// HMAC-SHA256 で用途別の鍵を導いて券用の暗号器を作る。元の鍵をそのまま
// 使い回さないので、券と OAuth トークン暗号文が互いに流用されることはない。
func NewSSETicketerFromKey(baseKeyB64 string) (*SSETicketer, error) {
	base, err := base64.StdEncoding.DecodeString(baseKeyB64)
	if err != nil {
		return nil, err
	}
	if len(base) == 0 {
		return nil, errors.New("sse ticket: empty base key")
	}
	mac := hmac.New(sha256.New, base)
	mac.Write([]byte(sseTicketPurpose))
	c, err := crypto.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return &SSETicketer{cipher: c, now: time.Now}, nil
}

// Issue は sub / email の本人用の券を作る。
func (t *SSETicketer) Issue(sub, email string) (string, time.Time, error) {
	exp := t.now().Add(sseTicketTTL)
	body, err := json.Marshal(sseTicketBody{
		Purpose: sseTicketPurpose,
		Sub:     sub,
		Email:   strings.ToLower(strings.TrimSpace(email)),
		Exp:     exp.Unix(),
	})
	if err != nil {
		return "", time.Time{}, err
	}
	ct, err := t.cipher.Encrypt(body)
	if err != nil {
		return "", time.Time{}, err
	}
	return base64.RawURLEncoding.EncodeToString(ct), exp, nil
}

// Verify は券を開けて、購読に使う宛先 (email、無ければ sub) を返す。
func (t *SSETicketer) Verify(ticket string) (string, error) {
	if ticket == "" {
		return "", errBadTicket
	}
	ct, err := base64.RawURLEncoding.DecodeString(ticket)
	if err != nil {
		return "", errBadTicket
	}
	pt, err := t.cipher.Decrypt(ct)
	if err != nil {
		return "", errBadTicket
	}
	var b sseTicketBody
	if err := json.Unmarshal(pt, &b); err != nil {
		return "", errBadTicket
	}
	if b.Purpose != sseTicketPurpose || b.Sub == "" || t.now().Unix() > b.Exp {
		return "", errBadTicket
	}
	if b.Email != "" {
		return b.Email, nil
	}
	return b.Sub, nil
}

// SetSSETicketTTLForTest は券の有効期限を差し替える (外部テスト用)。
func SetSSETicketTTLForTest(d time.Duration) func() {
	old := sseTicketTTL
	sseTicketTTL = d
	return func() { sseTicketTTL = old }
}

// Authenticator は Connect と同じ Bearer 検証 (auth.Interceptor.Authenticate)。
type Authenticator interface {
	Authenticate(ctx context.Context, authHeader string) (context.Context, error)
}

// SSETicketHandler は POST /sse/calls/ticket。Bearer で本人を確かめ、券を返す。
//
// レスポンス: {"ticket": "...", "expires_at": "RFC3339"}
func SSETicketHandler(authn Authenticator, t *SSETicketer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ctx, err := authn.Authenticate(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		token, err := auth.AuthorizeUser(ctx)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		email, _ := token.PrivateClaims()["email"].(string)
		ticket, exp, err := t.Issue(token.Subject(), email)
		if err != nil {
			log.Error().Err(err).Msg("sse: issue ticket")
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"ticket":     ticket,
			"expires_at": exp.UTC().Format(time.RFC3339),
		})
	})
}
