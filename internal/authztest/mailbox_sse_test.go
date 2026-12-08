package authztest

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	mailboxv1 "github.com/0utl1er-tech/phox-customer/gen/pb/mailbox/v1"
	"github.com/0utl1er-tech/phox-customer/internal/zoom"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 穴 4: CreateMailbox は役割を見ず、どの社員でも会社のメールボックスを
// 作れた (mailu 連携時は既存アドレスのパスワードを上書きして引き取れた。
// 引き取りの断り方は internal/service/mailbox/adopt_test.go)。
func TestCreateMailbox_CompanyOwnerOnly(t *testing.T) {
	e := newEnv(t)
	p := e.seed()
	addr := func() string { return "az-" + uuid.NewString()[:8] + "@authztest.invalid" }

	for name, who := range map[string]string{"staff": p.staff, "editor": p.editor, "outsider": p.outsider} {
		_, err := e.mailbox.CreateMailbox(t.Context(), as(e, who, &mailboxv1.CreateMailboxRequest{
			Address: addr(), Password: "pw-123456",
		}))
		requireCode(t, connect.CodePermissionDenied, err, name)
	}

	resp, err := e.mailbox.CreateMailbox(t.Context(), as(e, p.owner, &mailboxv1.CreateMailboxRequest{
		Address: addr(), Password: "pw-123456", DisplayName: "営業",
	}))
	require.NoError(t, err, "会社の owner は作れる")
	assert.NotEmpty(t, resp.Msg.Mailbox.Id)
}

// 穴 6: /sse/calls は認証無しで ?email= だけで着信通知を購読できた。
func TestSSECalls_RequiresTicket(t *testing.T) {
	e := newEnv(t)
	p := e.seed()

	// 以前のつなぎ方 (?email=) は断る。
	resp, err := http.Get(e.srv.URL + "/sse/calls?email=" + url.QueryEscape(p.owner+"@authztest.invalid"))
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Equal(t, 0, e.sseHub.ClientCount())

	// 券はトークンが無ければ出ない。
	resp, err = http.Post(e.srv.URL+"/sse/calls/ticket", "application/json", nil)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// 正規の使い方: Bearer で券を取り、券で購読し、本人宛ての通知を受け取る。
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/sse/calls/ticket", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", e.bearer(p.staff))
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body struct {
		Ticket    string `json:"ticket"`
		ExpiresAt string `json:"expires_at"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	_ = resp.Body.Close()
	require.NotEmpty(t, body.Ticket)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sreq, err := http.NewRequestWithContext(ctx, http.MethodGet, e.srv.URL+"/sse/calls?ticket="+url.QueryEscape(body.Ticket), nil)
	require.NoError(t, err)
	sresp, err := http.DefaultClient.Do(sreq)
	require.NoError(t, err)
	defer sresp.Body.Close()
	require.Equal(t, http.StatusOK, sresp.StatusCode)
	require.Eventually(t, func() bool { return e.sseHub.ClientCount() == 1 }, time.Second, 5*time.Millisecond)

	e.sseHub.Broadcast("", zoom.CallNotification{Type: "ringing", CallID: "authz-call"})
	r := bufio.NewReader(sresp.Body)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		line, err := r.ReadString('\n')
		require.NoError(t, err)
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, "authz-call") {
			return
		}
	}
	t.Fatal("ticket holder did not receive the notification")
}
