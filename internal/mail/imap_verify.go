package mail

import (
	"context"
	"errors"

	"github.com/emersion/go-imap/v2"
)

// ErrIMAPLoginRejected は IMAP サーバーが LOGIN を NO / BAD で断ったこと
// (パスワード違い等)。つながらない・TLS 失敗などとは区別する。
var ErrIMAPLoginRejected = errors.New("imap: login rejected")

// VerifyIMAPLogin は base の IMAP サーバーへ username / password で 1 回だけ
// ログインして、すぐ LOGOUT する。メールボックス登録時のパスワード確認用。
// ctx が先に切れたら待たずに戻る (接続は後ろで閉じる)。
func VerifyIMAPLogin(ctx context.Context, base IMAPConnBase, username, password string) error {
	done := make(chan error, 1)
	go func() {
		c, err := DialIMAP(IMAPConnectConfig{
			Host:                  base.Host,
			Port:                  base.Port,
			Username:              username,
			Password:              password,
			TLSMode:               base.TLSMode,
			TLSInsecureSkipVerify: base.TLSInsecureSkipVerify,
		})
		if err != nil {
			done <- classifyLoginError(err)
			return
		}
		_ = c.Close()
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func classifyLoginError(err error) error {
	var ie *imap.Error
	if errors.As(err, &ie) && (ie.Type == imap.StatusResponseTypeNo || ie.Type == imap.StatusResponseTypeBad) {
		return ErrIMAPLoginRejected
	}
	return err
}
