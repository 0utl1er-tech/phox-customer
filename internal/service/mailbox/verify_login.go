package mailbox

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/rs/zerolog/log"
)

// LoginVerifier は既にあるメールアカウントの資格情報を 1 回だけ確かめる
// (IMAP LOGIN)。資格情報が違う時は ErrLoginRejected を返す。それ以外の
// エラー (つながらない等) は「確かめられなかった」として扱う。
type LoginVerifier func(ctx context.Context, username, password string) error

// ErrLoginRejected は IMAP サーバーがログインを断ったこと (パスワード違い等)。
var ErrLoginRejected = errors.New("mailbox: login rejected")

// WithLoginVerifier は既存アカウント登録時のパスワード確認を付ける。
// main.go で MAILU_IMAP_HOST が設定されている時に呼ぶ。
func (s *MailboxService) WithLoginVerifier(v LoginVerifier) *MailboxService {
	s.verifyLogin = v
	return s
}

// 確かめの回数制限。間違ったパスワードで何度も IMAP LOGIN を打つと、
// メールサーバー側の失敗ログイン制限 (Mailu は IP 単位) に Phox の
// 送信元が引っかかり、ほかのメールボックスの取り込みまで止まりかねない。
// 同じアドレスへの確かめは verifyWindow の間に verifyMaxAttempts 回まで
// (pod ごと)。
const (
	verifyMaxAttempts = 3
	verifyWindow      = 10 * time.Minute
)

type verifyLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
	now  func() time.Time
}

func newVerifyLimiter() *verifyLimiter {
	return &verifyLimiter{hits: map[string][]time.Time{}, now: time.Now}
}

// allow は key への確かめを 1 回数え、上限を超えていれば false。
func (l *verifyLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < verifyWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= verifyMaxAttempts {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	return true
}

// checkExistingAccountPassword は既にあるアカウントを登録する前に、入力された
// パスワードでログインできるかを 1 回だけ確かめる。パスワードはログにも
// エラー文にも出さない。
func (s *MailboxService) checkExistingAccountPassword(ctx context.Context, address, username, password string) error {
	if s.verifyLogin == nil {
		// 確かめる手段が無い時は登録しない (確かめずに登録すると、取り込み
		// worker が違うパスワードでログインを繰り返し続ける)。
		return connect.NewError(connect.CodeFailedPrecondition,
			errors.New("既にあるアドレスのパスワードを確かめられないため登録できません"))
	}
	if !s.verifyLimit.allow(strings.ToLower(address)) {
		return connect.NewError(connect.CodeResourceExhausted,
			errors.New("確認の回数が多すぎます。しばらく待ってから試してください"))
	}
	vctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err := s.verifyLogin(vctx, username, password)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrLoginRejected):
		log.Info().Str("address", address).Msg("mailbox: existing account login rejected at registration")
		return connect.NewError(connect.CodeInvalidArgument, errors.New("パスワードが違います"))
	default:
		log.Warn().Err(err).Str("address", address).Msg("mailbox: could not verify existing account")
		return connect.NewError(connect.CodeUnavailable,
			errors.New("メールサーバーでパスワードを確かめられませんでした。しばらく待ってから試してください"))
	}
}
