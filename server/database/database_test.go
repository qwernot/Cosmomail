package database

import (
	"path/filepath"
	"testing"
	"time"

	"cosmomail/models"
)

func TestPartialUniqueIndexAllowsMultipleLocalSentMails(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "test.db")
	db := Init(dsn)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB() failed: %v", err)
	}
	defer sqlDB.Close()

	// 模拟旧版全表唯一索引（不带 WHERE message_uid > 0）
	if err := db.Exec("DROP INDEX IF EXISTS idx_mails_account_folder_uid").Error; err != nil {
		t.Fatalf("drop index failed: %v", err)
	}
	if err := db.Exec("CREATE UNIQUE INDEX idx_mails_account_folder_uid ON mails(account_id, folder, message_uid)").Error; err != nil {
		t.Fatalf("create legacy index failed: %v", err)
	}

	// 插入第一封本地发送邮件（message_uid = 0）
	first := &models.Mail{
		AccountID: 1,
		Folder:    "sent",
		MessageID: "<sent-1@cosmomail>",
		From:      "a@qq.com",
		To:        "b@qq.com",
		Subject:   "First sent",
		SentAt:    time.Now(),
	}
	if err := db.Create(first).Error; err != nil {
		t.Fatalf("insert first sent mail failed: %v", err)
	}

	// 再次运行迁移升级，应自动把旧索引升级为部分唯一索引 WHERE message_uid > 0
	cleanupDuplicateMails(db)

	// 插入第二封、第三封本地发送邮件（同 account_id, folder='sent', message_uid=0）应全部成功
	for i, msgID := range []string{"<sent-2@cosmomail>", "<sent-3@cosmomail>"} {
		m := &models.Mail{
			AccountID: 1,
			Folder:    "sent",
			MessageID: msgID,
			From:      "a@qq.com",
			To:        "c@qq.com",
			Subject:   "Sent mail",
			SentAt:    time.Now(),
		}
		if err := db.Create(m).Error; err != nil {
			t.Fatalf("insert local sent mail #%d failed: %v", i+2, err)
		}
	}

	// 远端同步的相同 (account_id, folder, message_uid > 0) 依然必须去重报错
	synced1 := &models.Mail{
		AccountID:  1,
		Folder:     "inbox",
		MessageID:  "<imap-42@example.com>",
		MessageUID: 42,
		From:       "x@example.com",
		To:         "a@qq.com",
		Subject:    "IMAP 42",
		SentAt:     time.Now(),
	}
	if err := db.Create(synced1).Error; err != nil {
		t.Fatalf("insert synced1 failed: %v", err)
	}
	syncedDup := &models.Mail{
		AccountID:  1,
		Folder:     "inbox",
		MessageID:  "<imap-42-dup@example.com>",
		MessageUID: 42,
		From:       "x@example.com",
		To:         "a@qq.com",
		Subject:    "IMAP 42 dup",
		SentAt:     time.Now(),
	}
	if err := db.Create(syncedDup).Error; err == nil {
		t.Fatal("expected duplicate message_uid > 0 insert to fail unique constraint, but succeeded")
	}
}
