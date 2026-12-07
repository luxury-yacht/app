package snapshot

import (
	"time"

	"github.com/luxury-yacht/app/backend/objectcatalog"
)

const certificateExpiryWarningWindow = 7 * 24 * time.Hour

func attentionGraceDeadline(created int64, now time.Time, grace time.Duration) time.Time {
	if created <= 0 || grace <= 0 {
		return time.Time{}
	}
	if deadline := time.UnixMilli(created).Add(grace); deadline.After(now) {
		return deadline
	}
	return time.Time{}
}

func earlierAttentionDeadline(current, candidate time.Time) time.Time {
	if current.IsZero() || candidate.Before(current) {
		return candidate
	}
	return current
}

func certificateExpiryCause(record attentionSourceRecord, now time.Time) (AttentionCause, time.Time) {
	expiration := record.ReportedStatuses[objectcatalog.ReportedStatusExpiration]
	if len(expiration) == 0 {
		return AttentionCause{}, time.Time{}
	}
	expires, err := time.Parse(time.RFC3339, expiration[0])
	if err != nil || expires.IsZero() {
		return AttentionCause{}, time.Time{}
	}
	if warningAt := certificateWarningTime(record, expires); now.Before(warningAt) {
		return AttentionCause{}, warningAt
	}
	if now.Before(expires) {
		return certificateTimedCause(attentionSignalCertificateExpiring, "Expires at ", expires), expires
	}
	return certificateTimedCause(attentionSignalCertificateExpired, "Expired at ", expires), time.Time{}
}

func certificateWarningTime(record attentionSourceRecord, expires time.Time) time.Time {
	warning := expires.Add(-certificateExpiryWarningWindow)
	if renewal := record.ReportedStatuses[objectcatalog.ReportedStatusRenewal]; len(renewal) > 0 {
		planned, err := time.Parse(time.RFC3339, renewal[0])
		if err == nil && planned.After(warning) && planned.Before(expires) {
			return planned
		}
	}
	return warning
}

func certificateTimedCause(signal attentionSignal, prefix string, expires time.Time) AttentionCause {
	return signalCause(signal, attentionPolicyForSignal(signal), prefix+expires.UTC().Format(time.RFC3339))
}
