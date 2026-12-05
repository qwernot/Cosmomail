package imap

import (
	"net"
	"testing"
	"time"

	"cosmomail/models"

	"github.com/emersion/go-imap/v2/imapclient"
)

func TestRequiresClientID(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{host: "imap.163.com", want: true},
		{host: " IMAP.126.COM ", want: true},
		{host: "imap.yeah.net", want: true},
		{host: "imap.qq.com", want: false},
		{host: "imap.exmail.qq.com", want: false},
		{host: "imap.gmail.com", want: false},
		{host: "outlook.office365.com", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			if got := requiresClientID(tt.host); got != tt.want {
				t.Fatalf("requiresClientID(%q) = %v, want %v", tt.host, got, tt.want)
			}
		})
	}
}

func TestIMAPClientCloseBypassesProtocolShutdown(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()

	client := &IMAPClient{
		Client:  imapclient.New(clientConn, nil),
		Account: &models.MailAccount{Email: "test@example.com"},
		conn:    clientConn,
	}

	done := make(chan struct{})
	go func() {
		client.Close()
		client.Close() // idempotent watchdog/application close race
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("IMAP transport close blocked")
	}
}

func TestWaitGreetingBeforeLogin(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	client := imapclient.New(clientConn, nil)

	// 模拟 QQ 邮箱：短暂延迟后才发出 * OK 欢迎语，确保 WaitGreeting 会完整等待
	go func() {
		time.Sleep(50 * time.Millisecond)
		_, _ = serverConn.Write([]byte("* OK [CAPABILITY IMAP4rev1 AUTH=LOGIN] QQMail XMIMAP4Server ready\r\n"))
	}()

	if err := client.WaitGreeting(); err != nil {
		t.Fatalf("WaitGreeting failed: %v", err)
	}
}
