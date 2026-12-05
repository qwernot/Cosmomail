package services

import (
	"path/filepath"
	"strings"
	"testing"

	"cosmomail/config"
	"cosmomail/crypto"
	"cosmomail/database"
	"cosmomail/models"
)

func TestAccountServiceUpdateEncryptsPasswordAndSavesSMTP(t *testing.T) {
	if err := crypto.Init("0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatalf("crypto.Init failed: %v", err)
	}

	dsn := filepath.Join(t.TempDir(), "accounts.db")
	db := database.Init(dsn)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB() failed: %v", err)
	}
	defer sqlDB.Close()

	svc := NewAccountService(db, config.Load())

	created, err := svc.Create(models.AccountRequest{
		Name:     "QQ测试",
		Email:    "123456@qq.com",
		Protocol: "imap",
		Host:     "imap.qq.com",
		Port:     993,
		Username: "123456@qq.com",
		Password: "old-auth-code",
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	// 模拟同步失败将账号置为 error
	if err := db.Model(&models.MailAccount{}).Where("id = ?", created.ID).
		Updates(map[string]interface{}{"status": "error", "error_msg": "timeout"}).Error; err != nil {
		t.Fatalf("set error status failed: %v", err)
	}

	// 更新 SMTP 与新密码（同时验证 smtp_port=0 会自动按 smtp_host 推断为 465）
	updated, err := svc.Update(created.ID, models.AccountRequest{
		Name:     "QQ测试-更新",
		Email:    "123456@qq.com",
		Protocol: "imap",
		Host:     "imap.qq.com",
		Port:     993,
		SmtpHost: "smtp.qq.com",
		SmtpPort: 0,
		Username: "123456@qq.com",
		Password: "new-auth-code",
		SyncMode: "unread",
		SyncDays: 30,
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	if updated.SmtpHost != "smtp.qq.com" || updated.SmtpPort != 465 {
		t.Fatalf("unexpected SMTP config: host=%q port=%d", updated.SmtpHost, updated.SmtpPort)
	}
	if updated.Status != "active" || updated.ErrorMsg != "" {
		t.Fatalf("expected error status reset to active, got status=%q err=%q", updated.Status, updated.ErrorMsg)
	}

	// 验证底层数据库中存的是密文 ENC:... 且重新读取时能正常解密为新密码
	var rawPwd string
	db.Raw("SELECT password FROM mail_accounts WHERE id = ?", created.ID).Scan(&rawPwd)
	if !strings.HasPrefix(rawPwd, "ENC:") {
		t.Fatalf("expected encrypted password in DB, got %q", rawPwd)
	}

	var loaded models.MailAccount
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("reload account failed: %v", err)
	}
	if loaded.Password != "new-auth-code" {
		t.Fatalf("expected decrypted password 'new-auth-code', got %q", loaded.Password)
	}
}
