//go:build unit

package service

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

func TestValidateRecipientEmail(t *testing.T) {
	validCases := []string{
		"user@example.com",
		"User.Name+tag@sub.example.co.uk",
		"Display Name <user@example.net>",
		"  USER@EXAMPLE.COM  ",
		"user_1-2@company.example",
		"user@xn--fiq228c.xn--fiqs8s",
		"a@b.io",
	}
	for _, email := range validCases {
		t.Run("valid/"+email, func(t *testing.T) {
			require.NoError(t, ValidateRecipientEmail(email))
			require.True(t, IsValidRecipientEmail(email))
		})
	}

	invalidCases := []struct {
		name  string
		email string
	}{
		{name: "empty", email: ""},
		{name: "whitespace_only", email: "   "},
		{name: "missing_at", email: "not-an-email"},
		{name: "missing_local", email: "@example.com"},
		{name: "missing_domain", email: "user@"},
		{name: "single_label_domain", email: "user@bar"},
		{name: "localhost", email: "user@localhost"},
		{name: "subdomain_localhost", email: "user@mail.localhost"},
		{name: "linuxdo_synthetic", email: "linuxdo-123@linuxdo-connect.invalid"},
		{name: "oidc_synthetic", email: "oidc-abc@oidc-connect.invalid"},
		{name: "wechat_synthetic", email: "wechat-xyz@wechat-connect.invalid"},
		{name: "dingtalk_synthetic", email: "dingtalk-uid@dingtalk-connect.invalid"},
		{name: "uppercase_invalid_tld", email: "User@Custom.INVALID"},
		{name: "local_tld", email: "user@host.local"},
		{name: "localdomain_tld", email: "user@host.localdomain"},
		{name: "internal_tld", email: "user@corp.internal"},
		{name: "test_tld", email: "user@example.test"},
		{name: "home_arpa", email: "user@home.arpa"},
		{name: "sub_home_arpa", email: "user@router.home.arpa"},
		{name: "ip_domain", email: "user@127.0.0.1"},
		{name: "ip_literal", email: "user@[127.0.0.1]"},
		{name: "numeric_tld", email: "user@example.123"},
		{name: "single_char_tld", email: "user@example.c"},
		{name: "leading_dot_local", email: ".user@example.com"},
		{name: "trailing_dot_local", email: "user.@example.com"},
		{name: "consecutive_dots_local", email: "a..b@example.com"},
		{name: "leading_hyphen_label", email: "user@-example.com"},
		{name: "trailing_hyphen_label", email: "user@example-.com"},
		{name: "trailing_dot_domain", email: "user@example.com."},
		{name: "header_injection", email: "user@example.com\r\nBcc: evil@example.com"},
		{name: "local_too_long", email: strings.Repeat("a", 65) + "@example.com"},
		{name: "total_too_long", email: strings.Repeat("a", 60) + "@" + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + "." + strings.Repeat("d", 60) + "." + strings.Repeat("e", 20) + ".com"},
		{name: "display_name_with_invalid_domain", email: "User <linuxdo-1@linuxdo-connect.invalid>"},
	}

	for _, tc := range invalidCases {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			err := ValidateRecipientEmail(tc.email)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidEmail)
			require.False(t, IsValidRecipientEmail(tc.email))
		})
	}
}

type emailValidationStubCache struct {
	setVerifyCalls atomic.Int64
	setResetCalls  atomic.Int64
}

func (c *emailValidationStubCache) GetVerificationCode(context.Context, string) (*VerificationCodeData, error) {
	return nil, nil
}
func (c *emailValidationStubCache) SetVerificationCode(context.Context, string, *VerificationCodeData, time.Duration) error {
	c.setVerifyCalls.Add(1)
	return nil
}
func (c *emailValidationStubCache) DeleteVerificationCode(context.Context, string) error { return nil }
func (c *emailValidationStubCache) IncrVerificationCodeAttempts(context.Context, string) (int, error) {
	return 0, nil
}
func (c *emailValidationStubCache) GetNotifyVerifyCode(context.Context, string) (*VerificationCodeData, error) {
	return nil, nil
}
func (c *emailValidationStubCache) SetNotifyVerifyCode(context.Context, string, *VerificationCodeData, time.Duration) error {
	return nil
}
func (c *emailValidationStubCache) DeleteNotifyVerifyCode(context.Context, string) error { return nil }
func (c *emailValidationStubCache) IncrNotifyVerifyCodeAttempts(context.Context, string) (int, error) {
	return 0, nil
}
func (c *emailValidationStubCache) GetPasswordResetToken(context.Context, string) (*PasswordResetTokenData, error) {
	return nil, nil
}
func (c *emailValidationStubCache) SetPasswordResetToken(context.Context, string, *PasswordResetTokenData, time.Duration) error {
	c.setResetCalls.Add(1)
	return nil
}
func (c *emailValidationStubCache) DeletePasswordResetToken(context.Context, string) error {
	return nil
}
func (c *emailValidationStubCache) ConsumePasswordResetToken(context.Context, string, string) (bool, error) {
	return false, nil
}
func (c *emailValidationStubCache) IsPasswordResetEmailInCooldown(context.Context, string) bool {
	return false
}
func (c *emailValidationStubCache) SetPasswordResetEmailCooldown(context.Context, string, time.Duration) error {
	return nil
}
func (c *emailValidationStubCache) IncrNotifyCodeUserRate(context.Context, int64, time.Duration) (int64, error) {
	return 1, nil
}
func (c *emailValidationStubCache) GetNotifyCodeUserRate(context.Context, int64) (int64, error) {
	return 0, nil
}

func TestEmailServiceRejectsInvalidRecipientBeforeSMTPAndCache(t *testing.T) {
	ctx := context.Background()
	srv, port := startFakeSMTPServer(t, true, false)
	repo := newNotificationEmailMemorySettingRepo()
	require.NoError(t, repo.SetMultiple(ctx, map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     "1", // unreachable if attempted
		SettingKeySMTPUsername: "user",
		SettingKeySMTPPassword: "pass",
		SettingKeySMTPFrom:     "noreply@example.com",
		SettingKeySMTPUseTLS:   "true",
	}))
	cache := &emailValidationStubCache{}
	emailSvc := NewEmailService(repo, cache)

	// SendEmailWithConfig must reject before dialing SMTP.
	err := emailSvc.SendEmailWithConfig(smtpTestConfig(port, true), "linuxdo-123@linuxdo-connect.invalid", "subject", "<p>body</p>")
	require.ErrorIs(t, err, ErrInvalidEmail)
	require.Equal(t, int64(0), srv.conns.Load())

	// SendEmail must reject before dialing SMTP or reading config.
	err = emailSvc.SendEmail(ctx, "user@bar", "subject", "<p>body</p>")
	require.ErrorIs(t, err, ErrInvalidEmail)
	require.Equal(t, int64(0), srv.conns.Load())

	// SendVerifyCode must reject before writing Redis cache.
	err = emailSvc.SendVerifyCode(ctx, "wechat-1@wechat-connect.invalid", "Sub2API")
	require.ErrorIs(t, err, ErrInvalidEmail)
	require.Equal(t, int64(0), cache.setVerifyCalls.Load())

	// SendPasswordResetEmail & WithCooldown must reject before writing token cache.
	err = emailSvc.SendPasswordResetEmail(ctx, "oidc-1@oidc-connect.invalid", "Sub2API", "https://example.com/reset")
	require.ErrorIs(t, err, ErrInvalidEmail)
	err = emailSvc.SendPasswordResetEmailWithCooldown(ctx, "dingtalk-1@dingtalk-connect.invalid", "Sub2API", "https://example.com/reset")
	require.ErrorIs(t, err, ErrInvalidEmail)
	require.Equal(t, int64(0), cache.setResetCalls.Load())

	// EmailQueueService must reject before enqueuing.
	queue := NewEmailQueueService(emailSvc, 1)
	defer queue.Stop()
	require.ErrorIs(t, queue.EnqueueVerifyCode("bad@localhost", "Sub2API"), ErrInvalidEmail)
	require.ErrorIs(t, queue.EnqueuePasswordReset("bad@linuxdo-connect.invalid", "Sub2API", "https://example.com/reset"), ErrInvalidEmail)
}

func TestNotificationEmailServiceRejectsInvalidRecipientWithoutDeliveryKeyOrFallback(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	smtpServer := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, repo.SetMultiple(ctx, smtpServer.settings()))

	emailSvc := NewEmailService(repo, nil)
	svc := NewNotificationEmailService(repo, emailSvc)

	input := NotificationEmailSendInput{
		Event:          NotificationEmailEventSubscriptionExpiryReminder,
		RecipientEmail: "linuxdo-42@linuxdo-connect.invalid",
		RecipientName:  "LinuxDo User",
		UserID:         42,
		SourceType:     "user_subscription",
		SourceID:       "999",
		ReminderKey:    "7d",
	}

	err := svc.Send(ctx, input)
	require.ErrorIs(t, err, ErrInvalidEmail)
	require.False(t, shouldFallbackNotificationEmail(err), "invalid recipient must never trigger legacy fallback")
	require.Equal(t, int64(0), smtpServer.messageCount())

	deliveryKey := notificationEmailDeliveryKey(input.Event, input.SourceType, input.SourceID, input.RecipientEmail, input.ReminderKey)
	_, getErr := repo.GetValue(ctx, deliveryKey)
	require.ErrorIs(t, getErr, ErrSettingNotFound, "invalid recipient must not write delivery dedup key")
}

func TestBackgroundNotificationsSilentlySkipInvalidRecipients(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	smtpServer := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, repo.SetMultiple(ctx, smtpServer.settings()))

	emailSvc := NewEmailService(repo, nil)
	notifSvc := NewNotificationEmailService(repo, emailSvc)

	// 1. Payment fulfillment notifications return nil and do not dial SMTP.
	paymentSvc := &PaymentService{notificationEmailService: notifSvc}
	order := &dbent.PaymentOrder{
		ID:        101,
		UserID:    7,
		UserEmail: "wechat-abc@wechat-connect.invalid",
		UserName:  "WeChatUser",
		Amount:    50,
	}
	require.NoError(t, paymentSvc.sendBalanceRechargeSuccessNotification(ctx, order))
	require.NoError(t, paymentSvc.sendSubscriptionPurchaseSuccessNotification(ctx, order))
	require.Equal(t, int64(0), smtpServer.messageCount())

	// 2. Subscription expiry reminder skips silently and does not dial SMTP.
	expirySvc := &SubscriptionExpiryService{notificationEmailService: notifSvc}
	sub := &UserSubscription{
		ID:        202,
		UserID:    7,
		ExpiresAt: time.Now().Add(7*24*time.Hour + time.Hour),
		User:      &User{ID: 7, Email: "linuxdo-7@linuxdo-connect.invalid", Username: "LinuxDoUser"},
		Group:     &Group{ID: 1, Name: "Pro"},
	}
	expirySvc.sendExpiryReminderIfDue(ctx, sub)
	require.Equal(t, int64(0), smtpServer.messageCount())

	// 3. BalanceNotifyService skips invalid recipients while still sending to valid ones.
	balanceSvc := NewBalanceNotifyService(emailSvc, repo, nil)
	balanceSvc.SetNotificationEmailService(notifSvc)
	balanceSvc.sendBalanceLowEmails(
		ctx,
		[]string{"oidc-1@oidc-connect.invalid", "bad-address", "valid@example.com"},
		7, "User", "oidc-1@oidc-connect.invalid", 1.0, 5.0, "Sub2API", "", "dedup-1",
	)
	require.Equal(t, int64(1), smtpServer.messageCount())

	// 4. ContentModerationService skips invalid recipient and leaves EmailSent = false.
	modSvc := &ContentModerationService{emailService: emailSvc}
	uid := int64(7)
	modLog := &ContentModerationLog{
		ID:        303,
		UserID:    &uid,
		UserEmail: "dingtalk-7@dingtalk-connect.invalid",
		Flagged:   true,
	}
	modSvc.sendFlaggedNotificationSideEffects(ctx, &ContentModerationConfig{EmailOnHit: true}, modLog, true)
	require.False(t, modLog.EmailSent)
	require.Equal(t, int64(1), smtpServer.messageCount())
}
