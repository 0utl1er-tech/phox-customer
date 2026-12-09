package mailbox

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	mailboxv1 "github.com/0utl1er-tech/phox-customer/gen/pb/mailbox/v1"
	db "github.com/0utl1er-tech/phox-customer/gen/sqlc"
	"github.com/0utl1er-tech/phox-customer/internal/mailu"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

// generatePassword は mailu アカウント用の強いランダムパスワードを返す
// (32 byte → base64url、約 43 文字)。Phox だけが保持する。
func generatePassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CreateMailbox registers a real mailbox (mailu account) the company owns.
// Only an owner of the company (User.role = owner) may register one; the
// creator automatically receives an owner MailboxPermit (mirrors CreateBook).
// The password is encrypted at rest and never returned.
//
// 既に mailu にあるアドレス (409) の扱い (2026-12 権限の穴ふさぎ):
//   - 以前は黙ってパスワードを上書きして引き取っていた。これだと誰でも
//     社員の既存メールボックス (joe@ など) を乗っ取れた。
//   - 引き取り自体は正規の使い方がある (3de2584: 既存の joe@ を Phox に
//     登録して送受信と全文取込みに使った)。そこで、今のパスワードを
//     入力した時だけ登録し、mailu 側のパスワードは変えない。入力された
//     パスワードは IMAP LOGIN で 1 回だけ確かめ、違えば登録しない
//     (違うまま登録すると取り込み worker が失敗ログインを繰り返し、
//     メールサーバー側の失敗ログイン制限に Phox が引っかかりうる)。
//   - パスワード無し (自動生成) で既存アドレスを指定したら断る。
func (s *MailboxService) CreateMailbox(
	ctx context.Context,
	req *connect.Request[mailboxv1.CreateMailboxRequest],
) (*connect.Response[mailboxv1.CreateMailboxResponse], error) {
	// 会社のメールボックスを増やせるのは会社の owner だけ。
	caller, err := s.authorizer.RequireCompanyOwner(ctx)
	if err != nil {
		return nil, err
	}
	callerID := caller.ID

	smtpUsername := strings.TrimSpace(req.Msg.SmtpUsername)
	if smtpUsername == "" {
		smtpUsername = req.Msg.Address
	}

	// パスワードの決定:
	//  - provisioner あり: 指定が無ければ Phox がランダム生成 (人はパスワードを
	//    知らなくてよい = Phox が完全に支配)。mailu にアカウントを作成する。
	//  - provisioner なし: 既存アカウント登録モード。パスワードは必須。
	password := req.Msg.Password
	passwordGiven := password != ""
	if password == "" {
		if s.provisioner == nil {
			return nil, connect.NewError(connect.CodeInvalidArgument,
				fmt.Errorf("パスワードを指定してください (mailu 自動作成が無効なため)"))
		}
		gen, gerr := generatePassword()
		if gerr != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("generate password: %w", gerr))
		}
		password = gen
	}

	// createdInMailu が true のときだけ、DB 失敗時に mailu アカウントを消す
	// (取り込んだ既存アカウントは勝手に削除しない)。
	createdInMailu := false
	if s.provisioner != nil {
		// mailu にアカウントを作成 (enable_imap=true, allow_spoofing=false)。
		if perr := s.provisioner.CreateUser(ctx, req.Msg.Address, password, req.Msg.DisplayName); perr != nil {
			if errors.Is(perr, mailu.ErrConflict) {
				// 既存アカウント: mailu 側のパスワードは変えない (上のコメント参照)。
				if !passwordGiven {
					return nil, connect.NewError(connect.CodeAlreadyExists,
						fmt.Errorf("このアドレスは既にメールサーバーにあります。登録するには今のパスワードを入力してください"))
				}
				// 入力されたパスワードでログインできるかを 1 回だけ確かめる。
				if verr := s.checkExistingAccountPassword(ctx, req.Msg.Address, smtpUsername, password); verr != nil {
					return nil, verr
				}
				log.Info().Str("address", req.Msg.Address).Str("caller", callerID).
					Msg("mailbox: registered existing mailu account with verified password (no password change)")
			} else {
				return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("mailu provision: %w", perr))
			}
		} else {
			createdInMailu = true
		}
	} else if s.verifyLogin != nil {
		// 既存アカウント登録モード (mailu 自動作成なし) でも、確かめる手段が
		// あれば確かめる。無い環境 (staging 等) は従来どおり確かめずに登録する。
		if verr := s.checkExistingAccountPassword(ctx, req.Msg.Address, smtpUsername, password); verr != nil {
			return nil, verr
		}
	}

	passwordEnc, err := s.cipher.EncryptString(password)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to encrypt password: %w", err))
	}

	mailboxID := uuid.New()
	mb, err := s.queries.CreateMailbox(ctx, db.CreateMailboxParams{
		ID:           mailboxID,
		CompanyID:    caller.CompanyID,
		Address:      req.Msg.Address,
		DisplayName:  req.Msg.DisplayName,
		SmtpUsername: smtpUsername,
		PasswordEnc:  passwordEnc,
		Active:       true,
	})
	if err != nil {
		// DB 挿入に失敗したら、このリクエストで新規作成した mailu アカウントだけを
		// 消して孤児を防ぐ。取り込んだ既存アカウントは消さない。
		if s.provisioner != nil && createdInMailu {
			if derr := s.provisioner.DeleteUser(ctx, req.Msg.Address); derr != nil {
				log.Warn().Err(derr).Str("address", req.Msg.Address).
					Msg("mailbox: failed to roll back mailu account after DB error")
			}
		}
		if isUniqueViolation(err) {
			return nil, connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("このアドレスのメールボックスは既に登録されています"))
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to create mailbox: %w", err))
	}

	// 作成者を owner として登録。
	if _, err := s.queries.CreateMailboxPermit(ctx, db.CreateMailboxPermitParams{
		ID:        uuid.New(),
		MailboxID: mailboxID,
		UserID:    callerID,
		Role:      db.RoleOwner,
	}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to create owner permit: %w", err))
	}

	return connect.NewResponse(&mailboxv1.CreateMailboxResponse{
		Mailbox: mailboxToProto(mb, db.RoleOwner),
	}), nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "23505") ||
		strings.Contains(s, "duplicate key") ||
		strings.Contains(s, "unique constraint")
}
