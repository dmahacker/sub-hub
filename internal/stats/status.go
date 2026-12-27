package stats

import (
	"errors"
	"time"
)

var ErrInvalidInstance = errors.New("invalid traffic instance")

// InstanceStatus exposes collector state without credentials or internal segment data.
type InstanceStatus struct {
	Instance
	Status       string         `json:"status"`
	LastSample   *time.Time     `json:"lastSample"`
	LastSealedAt *time.Time     `json:"lastSealedAt,omitempty"`
	LastGap      string         `json:"lastGap,omitempty"`
	LastGapAt    *time.Time     `json:"lastGapAt,omitempty"`
	Identity     IdentityStatus `json:"identity"`
}

type IdentityStatus struct {
	State            string     `json:"state"`
	Device           string     `json:"device"`
	Config           string     `json:"config"`
	GeneratedAt      *time.Time `json:"generatedAt"`
	LatestAt         *time.Time `json:"latestAt"`
	CheckedAt        *time.Time `json:"checkedAt"`
	ResponseTooLarge bool       `json:"responseTooLarge,omitempty"`
}
