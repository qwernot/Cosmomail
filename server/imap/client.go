// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026  magiccode (魔法代码)

package imap

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"cosmomail/buildinfo"
	"cosmomail/config"
	"cosmomail/models"
	"cosmomail/oauth2"
	pop3pkg "cosmomail/pop3"
	"cosmomail/proxy"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// MailClient 统一邮件客户端接口（IMAP / POP3 共用）
type MailClient interface {
	Authenticate() error
	Close()
}

// IMAPClient 封装 go-imap/v2 客户端连接，提供连接/认证/关闭等基础操作
type IMAPClient struct {
	Client    *imapclient.Client // 底层 IMAP 客户端
	Account   *models.MailAccount
	config    *config.Config
	conn      net.Conn
	closeOnce sync.Once
}

// NewIMAPClient 创建新的 IMAP 邮件连接实例
func NewIMAPClient(account *models.MailAccount, cfg *config.Config) (*IMAPClient, error) {
	host := account.ImapHost
	port := account.Port
	addr := net.JoinHostPort(host, strconv.Itoa(port))

	// 构建 TLS 配置（默认使用 TLS）
	// 注意：Go 1.24+ 默认不再包含 AES-CBC 等旧版密码套件，
	// 国内邮箱服务器（新浪/163等）可能仍需这些套件，此处显式指定以确保兼容。
	tlsConfig := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
		CipherSuites: []uint16{
			tls.TLS_AES_128_GCM_SHA256,
			tls.TLS_AES_256_GCM_SHA384,
			tls.TLS_CHACHA20_POLY1305_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
			tls.TLS_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_RSA_WITH_AES_256_CBC_SHA,
		},
	}

	client, conn, err := dialIMAPTLS(account, addr, tlsConfig, &imapclient.Options{})
	if err != nil {
		return nil, err
	}

	return &IMAPClient{
		Client:  client,
		Account: account,
		config:  cfg,
		conn:    conn,
	}, nil
}

// dialIMAPTLS keeps the transport connection alongside go-imap's Client.
// The library's Client.Close first acquires internal state locks; a malformed
// or half-closed server session can leave that lock held forever. Keeping the
// raw connection lets the worker break any blocked read/write independently.
func dialIMAPTLS(account *models.MailAccount, addr string, tlsConfig *tls.Config, options *imapclient.Options) (*imapclient.Client, net.Conn, error) {
	customDialer, err := proxy.Dialer(account.ProxyEnabled, account.ProxyURL)
	if err != nil {
		return nil, nil, fmt.Errorf("代理配置错误: %w", err)
	}

	var rawConn net.Conn
	if customDialer != nil {
		rawConn, err = customDialer("tcp", addr)
		if err != nil {
			return nil, nil, fmt.Errorf("通过代理连接 %s 失败: %w", addr, err)
		}
	} else {
		dialer := net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		rawConn, err = dialer.Dial("tcp", addr)
		if err != nil {
			return nil, nil, fmt.Errorf("连接 %s 失败: %w", addr, err)
		}
	}

	tlsConfig = tlsConfig.Clone()
	if tlsConfig.NextProtos == nil {
		tlsConfig.NextProtos = []string{"imap"}
	}
	tlsConn := tls.Client(rawConn, tlsConfig)
	if err := tlsConn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		rawConn.Close()
		return nil, nil, fmt.Errorf("设置 TLS 超时失败 (%s): %w", addr, err)
	}
	if err := tlsConn.Handshake(); err != nil {
		rawConn.Close()
		return nil, nil, fmt.Errorf("TLS 握手失败 (%s): %w", addr, err)
	}
	_ = tlsConn.SetDeadline(time.Time{})

	if options == nil {
		options = &imapclient.Options{}
	}
	client := imapclient.New(tlsConn, options)
	// RFC 3501/9051 要求客户端必须先收到服务端 * OK 欢迎语后再发送 LOGIN 等命令。
	// go-imap/v2 的 Login() 不会自动等待 greeting，导致在 RTT 稍高时抢发 T1 LOGIN；
	// QQ 邮箱 XMIMAP4Server 会直接丢弃 greeting 前到达的命令，引发登录永久挂起直至超时。
	if err := client.WaitGreeting(); err != nil {
		_ = tlsConn.Close()
		return nil, nil, fmt.Errorf("等待 IMAP 服务端欢迎语失败 (%s): %w", addr, err)
	}
	return client, tlsConn, nil
}

// NewMailClient 根据协议类型创建对应的邮件客户端（IMAP / POP3）
func NewMailClient(account *models.MailAccount, cfg *config.Config) (MailClient, error) {
	switch account.Protocol {
	case "pop3", "pop3-no-ssl":
		return pop3pkg.NewPOP3Client(account, cfg)
	default:
		return NewIMAPClient(account, cfg)
	}
}

// Authenticate 根据账号 AuthType 自动选择认证方式：
//   - password（默认）：传统 LOGIN 命令
//   - oauth2_*：XOAUTH2 SASL 认证（自动刷新 Token）
func (c *IMAPClient) Authenticate() error {
	// OAuth2 认证路径
	if oauth2.IsOAuth2Account(c.Account.AuthType) {
		return c.authenticateOAuth2()
	}
	// 传统密码认证路径
	return c.authenticateLogin()
}

// formatAccountIdentity 避免 username 与 email 相同时打印重复的 email@email
func formatAccountIdentity(username, email string) string {
	u := strings.TrimSpace(username)
	e := strings.TrimSpace(email)
	if u == "" || strings.EqualFold(u, e) {
		return e
	}
	return u + "@" + e
}

// authenticateOAuth2 使用 XOAUTH2 SASL 进行 OAuth2 认证
func (c *IMAPClient) authenticateOAuth2() error {
	providerName := oauth2.ParseAuthType(c.Account.AuthType)
	if providerName == "" {
		return fmt.Errorf("无效的 OAuth2 认证类型: %s", c.Account.AuthType)
	}

	provider, clientID, err := oauth2.ResolveProviderAndClientID(providerName, c.Account.CustomClientId)
	if err != nil {
		return fmt.Errorf("OAuth2 Provider 解析失败: %w", err)
	}

	accessToken := c.resolveAccessToken(provider, clientID)
	if accessToken == "" {
		return fmt.Errorf("无法获取有效的 AccessToken（可能需要重新授权）")
	}

	// 发送 ID 命令（同 LOGIN 流程）
	c.sendClientID()

	// 使用 XOAUTH2 SASL 机制进行 OAuth2 认证（Microsoft/Gmail IMAP 均支持 XOAUTH2）
	saslClient := &XOAUTH2Client{
		Username: c.Account.Email,
		Token:    accessToken,
	}

	if err := c.Client.Authenticate(saslClient); err != nil {
		return fmt.Errorf("IMAP XOAUTH2 认证失败 (%s): %w", formatAccountIdentity(c.Account.Username, c.Account.Email), err)
	}
	log.Printf("✅ IMAP XOAUTH2 认证成功: %s [Provider=%s]", c.Account.Email, providerName)
	return nil
}

// XOAUTH2Client 实现 sasl.Client 接口，使用 XOAUTH2 SASL 机制
// 微软 Outlook IMAP (outlook.office365.com) 不支持 OAUTHBEARER，仅支持 XOAUTH2
type XOAUTH2Client struct {
	Username string
	Token    string
}

// Start 返回 SASL 机制名称和初始响应
func (c *XOAUTH2Client) Start() (string, []byte, error) {
	// XOAUTH2 格式: "user={email}\x01auth=Bearer {token}\x01\x01"
	resp := []byte("user=" + c.Username + "\x01auth=Bearer " + c.Token + "\x01\x01")
	return "XOAUTH2", resp, nil
}

// Next 处理服务器挑战（XOAUTH2 成功时无挑战，失败时返回空响应中止）
func (c *XOAUTH2Client) Next(challenge []byte) ([]byte, error) {
	return []byte{}, nil
}

// resolveAccessToken 获取有效的 Access Token，过期则自动刷新
func (c *IMAPClient) resolveAccessToken(provider oauth2.OAuth2Provider, clientID string) string {
	// 检查是否需要刷新（提前 2 分钟刷新）
	if c.Account.TokenExpiresAt != nil {
		expiresAt := c.Account.TokenExpiresAt.Add(-2 * time.Minute)
		if time.Now().Before(expiresAt) && c.Account.Password != "" {
			// Password 字段复用存储内存中的 Access Token（运行时有效）
			// 注：Password 在 AfterFind 后是明文，但 OAuth2 模式下这里存的是 AT
			_ = clientID // 避免未使用警告，实际使用场景中 Password 即为 AT
			return c.Account.Password
		}
	}

	// Token 过期或不存在，尝试使用 RefreshToken 刷新
	if c.Account.RefreshToken == "" {
		log.Printf("[WARN] OAuth2 账号 %s 无 RefreshToken，需要用户重新授权", c.Account.Email)
		return ""
	}

	log.Printf("🔄 正在刷新 AccessToken (%s@%s)...", c.Account.Email, provider.Name())
	tokenResp, err := provider.RefreshAccessToken(context.Background(), clientID, c.Account.RefreshToken)
	if err != nil {
		log.Printf("❌ RefreshToken 刷新失败 (%s): %v", c.Account.Email, err)
		return ""
	}

	// 更新本地缓存（注意：此处仅更新运行时值，数据库更新需由上层调用方处理）
	c.Account.Password = tokenResp.AccessToken
	now := time.Now()
	expiresAt := now.Add(tokenResp.ExpiresIn)
	c.Account.TokenExpiresAt = &expiresAt

	// 如果微软返回了新的 RefreshToken，记录日志提示保存
	if tokenResp.RefreshToken != "" {
		log.Printf("[INFO] Provider %s 返回了新 RefreshToken for %s，建议保存到数据库", provider.Name(), c.Account.Email)
		c.Account.RefreshToken = tokenResp.RefreshToken
	}

	log.Printf("✅ AccessToken 刷新成功: %s (有效期 %v)", c.Account.Email, tokenResp.ExpiresIn)
	return tokenResp.AccessToken
}

// authenticateLogin 使用传统 LOGIN 命令进行密码认证
func (c *IMAPClient) authenticateLogin() error {
	if c.Account.Password == "" {
		return fmt.Errorf("密码为空，无法认证")
	}

	c.sendClientID()

	if err := c.Client.Login(c.Account.Username, c.Account.Password).Wait(); err != nil {
		return fmt.Errorf("IMAP 登录失败 (%s): %w", formatAccountIdentity(c.Account.Username, c.Account.Email), err)
	}
	log.Printf("✅ IMAP 认证成功: %s", c.Account.Email)
	return nil
}

// sendClientID 发送 IMAP ID 命令声明客户端身份（RFC 2971）
// 163/126等网易邮箱要求客户端必须发送ID命令，否则会返回 "SELECT Unsafe Login" 错误
func (c *IMAPClient) sendClientID() {
	// 网易邮箱会在未发送 ID 时拒绝 SELECT；其他主流服务并不要求它。
	// 一些服务器（已在 QQ IMAP 上复现）会接受 ID 命令却永不返回响应，
	// 而 go-imap 的 IDCommand.Wait 没有上下文参数，会永久卡住整个同步 Worker。
	// 因此只对明确要求 ID 的服务器发送，避免把非必要能力变成单点阻塞。
	if !requiresClientID(c.Account.ImapHost) {
		return
	}

	idData := &imap.IDData{
		Name:    "Cosmo Mail",
		Version: buildinfo.Version,
		Vendor:  "Cosmo Mail",
	}
	if _, err := c.Client.ID(idData).Wait(); err != nil {
		// ID 命令失败不阻塞登录（部分服务器可能不支持），仅记录日志
		log.Printf("⚠️  发送 IMAP ID 命令失败 (可能服务器不支持): %v", err)
	}
}

func requiresClientID(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "imap.163.com", "imap.126.com", "imap.yeah.net":
		return true
	default:
		return false
	}
}

// SelectINBOX 选择收件箱并返回状态信息
func (c *IMAPClient) SelectINBOX() (*imap.SelectData, error) {
	return c.SelectMailbox("INBOX")
}

// SelectMailbox 选择指定邮箱（如 INBOX, Sent 等）并返回状态信息
func (c *IMAPClient) SelectMailbox(name string) (*imap.SelectData, error) {
	mbox, err := c.Client.Select(name, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("选择 %s 失败: %w", name, err)
	}
	return mbox, nil
}

// Noop 发送 NOOP 命令探测长连接是否仍存活
func (c *IMAPClient) Noop() error {
	if c == nil || c.Client == nil {
		return fmt.Errorf("IMAP 客户端未初始化")
	}
	if err := c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}
	defer func() { _ = c.SetDeadline(time.Time{}) }()
	return c.Client.Noop().Wait()
}

// ResolveSentMailbox 通过 IMAP LIST 自动识别“已发送”文件夹名称：
// 1. 优先匹配 RFC 6154 \Sent 特殊用途属性（适配 Gmail/163/QQ/Outlook 等）
// 2. 回退匹配常见已发送文件夹名称
func (c *IMAPClient) ResolveSentMailbox() string {
	if c == nil || c.Client == nil {
		return "Sent"
	}
	mailboxes, err := c.Client.List("", "*", nil).Collect()
	if err != nil || len(mailboxes) == 0 {
		return "Sent"
	}

	// 第一优先级：\Sent 特殊属性
	for _, mbox := range mailboxes {
		for _, attr := range mbox.Attrs {
			if attr == imap.MailboxAttrSent {
				return mbox.Mailbox
			}
		}
	}

	// 第二优先级：按常见名称匹配（保留服务器原始大小写）
	candidates := []string{
		"sent",
		"sent messages",
		"[gmail]/sent mail",
		"sent items",
		"已发送",
	}
	for _, want := range candidates {
		for _, mbox := range mailboxes {
			if strings.EqualFold(strings.TrimSpace(mbox.Mailbox), want) {
				return mbox.Mailbox
			}
		}
	}

	return "Sent"
}

// Close 关闭连接（保持非阻塞，兼容 watchdog/超时中止路径）
func (c *IMAPClient) Close() {
	c.ForceClose()
}

// GracefulClose 在正常退出或释放空闲连接时先发送 LOGOUT（带短超时），再关闭底层连接，
// 避免 QQ/163 等服务器残留未释放会话占用并发连接额度。
func (c *IMAPClient) GracefulClose() {
	if c == nil {
		return
	}
	if c.Client != nil && c.conn != nil {
		_ = c.conn.SetDeadline(time.Now().Add(2 * time.Second))
		_ = c.Client.Logout().Wait()
	}
	c.ForceClose()
}

// ForceClose bypasses go-imap's internal mutexes and closes the TLS transport
// directly. It is safe to call from the watchdog while another command waits.
func (c *IMAPClient) ForceClose() {
	c.closeOnce.Do(func() {
		if c.conn != nil {
			if err := c.conn.Close(); err != nil && !strings.Contains(strings.ToLower(err.Error()), "closed") {
				log.Printf("⚠️  IMAP 连接释放异常 (%s): %v", c.Account.Email, err)
			}
		}
	})
}

func (c *IMAPClient) SetDeadline(deadline time.Time) error {
	if c.conn == nil {
		return nil
	}
	return c.conn.SetDeadline(deadline)
}

// DeleteMessage 通过 UID 删除服务器上的邮件（Store + \Deleted 标志 → Expunge/UID Expunge）
func (c *IMAPClient) DeleteMessage(uid uint32) error {
	// 先选择 INBOX（使用读写模式）
	selectData, err := c.SelectINBOX()
	if err != nil {
		return fmt.Errorf("选择 INBOX 失败: %w", err)
	}

	// 检查服务器是否允许设置删除标志（\Deleted 是否在 PermanentFlags 中）
	canDelete := false
	for _, f := range selectData.PermanentFlags {
		if f == imap.FlagDeleted || f == imap.FlagWildcard {
			canDelete = true
			break
		}
	}
	if !canDelete {
		return fmt.Errorf("INBOX 不支持删除操作（PermanentFlags 中无 \\Deleted）")
	}

	// 设置 \Deleted 标志
	uidSet := imap.UIDSetNum(imap.UID(uid))
	storeCmd := c.Client.Store(uidSet, &imap.StoreFlags{
		Op:    imap.StoreFlagsAdd,
		Flags: []imap.Flag{imap.FlagDeleted},
	}, nil)
	if err := storeCmd.Close(); err != nil {
		return fmt.Errorf("标记删除标志失败 (UID=%d): %w", uid, err)
	}

	// 优先尝试 UID EXPUNGE (RFC 4315)，更精确地只删除指定 UID 的邮件
	// 如果服务器不支持，则回退到普通 EXPUNGE
	uidExpungeErr := c.tryUIDExpunge(uid)
	if uidExpungeErr == nil {
		log.Printf("🗑️  已通过 UID EXPUNGE 从源服务器删除邮件 (UID=%d, %s)", uid, c.Account.Email)
		return nil
	}

	log.Printf("[INFO] UID EXPUNGE 不可用，尝试普通 EXPUNGE (UID=%d): %v", uid, uidExpungeErr)

	// 回退：执行普通 Expunge 永久删除所有已标记邮件
	expungeCmd := c.Client.Expunge()
	if err := expungeCmd.Close(); err != nil {
		return fmt.Errorf("Expunge 失败 (UID=%d): %w", uid, err)
	}

	log.Printf("🗑️  已通过 EXPUNGE 从源服务器删除邮件 (UID=%d, %s)", uid, c.Account.Email)
	return nil
}

// tryUIDExpunge 尝试使用 UID EXPUNGE 命令（RFC 4315）
// 只删除指定 UID 的邮件，不影响其他已标记删除的邮件
func (c *IMAPClient) tryUIDExpunge(uid uint32) error {
	uidSet := imap.UIDSetNum(imap.UID(uid))
	uidExpungeCmd := c.Client.UIDExpunge(uidSet)
	if err := uidExpungeCmd.Close(); err != nil {
		return err
	}
	return nil
}

// TestConnection 测试邮箱账号的连接是否可用（根据协议自动选择）
func TestConnection(account *models.MailAccount, cfg *config.Config) error {
	client, err := NewMailClient(account, cfg)
	if err != nil {
		return err
	}
	defer client.Close()

	// POP3 认证后额外验证邮件列表
	if pc, ok := client.(*pop3pkg.POP3Client); ok {
		if err := pc.Authenticate(); err != nil {
			return err
		}
		_, err = pc.MessageCount()
		return err
	}

	// IMAP：认证 + 选择 INBOX
	if ic, ok := client.(*IMAPClient); ok {
		if err := ic.Authenticate(); err != nil {
			return err
		}
		_, err = ic.SelectINBOX()
		return err
	}

	return fmt.Errorf("未知的协议类型: %s", account.Protocol)
}
