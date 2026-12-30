package service

import (
	"fmt"
	"net/mail"
	"regexp"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	emailAddressMaxLength = 254
	emailLocalMaxLength   = 64
	emailDomainMaxLength  = 253
	emailLabelMaxLength   = 63
)

var (
	// ErrInvalidEmail 表示收件人邮箱地址格式非法或属于不可投递的合成/保留域名。
	ErrInvalidEmail = infraerrors.BadRequest("INVALID_EMAIL", "invalid email address")

	emailDomainLabelPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	emailTLDAlphaPattern    = regexp.MustCompile(`^[a-z]{2,63}$`)
	emailTLDPunycodePattern = regexp.MustCompile(`^xn--[a-z0-9-]{1,59}[a-z0-9]$`)
	undeliverableEmailTLDs  = map[string]struct{}{
		"invalid":     {},
		"localhost":   {},
		"local":       {},
		"localdomain": {},
		"internal":    {},
		"test":        {},
	}
)

// ValidateRecipientEmail 对发信收件人地址执行严格前置校验：
// 1. 拒绝换行符、空地址及无法通过 RFC 5322 解析的地址；
// 2. 校验本地部分与域名格式（总长 <=254、本地部分 <=64、至少两级合法域名标签、合法 TLD）；
// 3. 拦截平台 OAuth 合成邮箱域名及 RFC 保留的不可投递域名（.invalid、.localhost、.local、.localdomain、.internal、.test、home.arpa）。
func ValidateRecipientEmail(raw string) error {
	_, err := parseRecipientSMTPAddress(raw)
	return err
}

// IsValidRecipientEmail 判断给定收件人邮箱地址是否可发信。
func IsValidRecipientEmail(raw string) bool {
	return ValidateRecipientEmail(raw) == nil
}

func parseRecipientSMTPAddress(value string) (*mail.Address, error) {
	address, err := parseSMTPAddress(value, "recipient")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEmail, err)
	}
	if err := validateDeliverableEmailAddress(address.Address); err != nil {
		return nil, fmt.Errorf("invalid SMTP recipient address: %w", err)
	}
	return address, nil
}

func validateDeliverableEmailAddress(addr string) error {
	if addr == "" || len(addr) > emailAddressMaxLength {
		return fmt.Errorf("%w: address length out of range", ErrInvalidEmail)
	}

	local, domain, ok := strings.Cut(addr, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
		return fmt.Errorf("%w: malformed address", ErrInvalidEmail)
	}

	if err := validateEmailLocalPart(local); err != nil {
		return err
	}

	normalizedDomain := strings.ToLower(domain)
	if err := validateEmailDomain(normalizedDomain); err != nil {
		return err
	}

	if isUndeliverableEmailDomain(normalizedDomain) {
		return fmt.Errorf("%w: undeliverable domain %q", ErrInvalidEmail, normalizedDomain)
	}

	return nil
}

func validateEmailLocalPart(local string) error {
	if len(local) == 0 || len(local) > emailLocalMaxLength {
		return fmt.Errorf("%w: local part length out of range", ErrInvalidEmail)
	}
	if local[0] == '.' || local[len(local)-1] == '.' || strings.Contains(local, "..") {
		return fmt.Errorf("%w: invalid dot placement in local part", ErrInvalidEmail)
	}
	for i := 0; i < len(local); i++ {
		if !isEmailLocalAtomByte(local[i]) {
			return fmt.Errorf("%w: unsupported character in local part", ErrInvalidEmail)
		}
	}
	return nil
}

func isEmailLocalAtomByte(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '.', '!', '#', '$', '%', '&', '\'', '*', '+', '-', '/', '=', '?', '^', '_', '`', '{', '|', '}', '~':
		return true
	default:
		return false
	}
}

func validateEmailDomain(domain string) error {
	if len(domain) == 0 || len(domain) > emailDomainMaxLength {
		return fmt.Errorf("%w: domain length out of range", ErrInvalidEmail)
	}
	if domain[0] == '.' || domain[len(domain)-1] == '.' || strings.Contains(domain, "..") {
		return fmt.Errorf("%w: invalid dot placement in domain", ErrInvalidEmail)
	}

	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return fmt.Errorf("%w: domain must include a top-level domain", ErrInvalidEmail)
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > emailLabelMaxLength || !emailDomainLabelPattern.MatchString(label) {
			return fmt.Errorf("%w: invalid domain label", ErrInvalidEmail)
		}
	}

	tld := labels[len(labels)-1]
	if !emailTLDAlphaPattern.MatchString(tld) && !emailTLDPunycodePattern.MatchString(tld) {
		return fmt.Errorf("%w: invalid top-level domain", ErrInvalidEmail)
	}
	return nil
}

func isUndeliverableEmailDomain(domain string) bool {
	if isReservedEmail("x@" + domain) {
		return true
	}
	if domain == "home.arpa" || strings.HasSuffix(domain, ".home.arpa") {
		return true
	}
	lastDot := strings.LastIndexByte(domain, '.')
	tld := domain
	if lastDot >= 0 && lastDot < len(domain)-1 {
		tld = domain[lastDot+1:]
	}
	_, reserved := undeliverableEmailTLDs[tld]
	return reserved
}
