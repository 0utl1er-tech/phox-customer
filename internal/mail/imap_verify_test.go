package mail_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/0utl1er-tech/phox-customer/internal/mail"
)

func verifyBase(t *testing.T, addr string) mail.IMAPConnBase {
	t.Helper()
	host, port := splitHostPort(t, addr)
	return mail.IMAPConnBase{Host: host, Port: port, TLSMode: mail.IMAPTLSNone}
}

// 正しいパスワードは nil、違うパスワードは mail.ErrIMAPLoginRejected、
// つながらない時はそれ以外のエラー (区別して画面の返事を変える)。
func TestVerifyIMAPLogin(t *testing.T) {
	f := newFakeServer(t)
	base := verifyBase(t, f.addr)
	ctx := context.Background()

	if err := mail.VerifyIMAPLogin(ctx, base, testUsername, testPassword); err != nil {
		t.Fatalf("正しいパスワードで失敗: %v", err)
	}
	if err := mail.VerifyIMAPLogin(ctx, base, testUsername, "wrong"); !errors.Is(err, mail.ErrIMAPLoginRejected) {
		t.Fatalf("違うパスワードは mail.ErrIMAPLoginRejected のはず: %v", err)
	}

	// 閉じたポート: 断られたのではなく、つながらない。
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := verifyBase(t, ln.Addr().String())
	_ = ln.Close()
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err = mail.VerifyIMAPLogin(cctx, closed, testUsername, testPassword)
	if err == nil || errors.Is(err, mail.ErrIMAPLoginRejected) {
		t.Fatalf("つながらない時は rejected 以外のエラーのはず: %v", err)
	}
}
