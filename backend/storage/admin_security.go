package storage

import "time"

// AdminSecurity is the single Hub administrator's state, separate from upstream accounts.
type AdminSecurity struct {
	ID             uint `gorm:"primaryKey;autoIncrement:false"`
	Revision       uint64
	Secret         string `gorm:"type:text" json:"-"`
	LastStep       int64
	RecoveryHashes string `gorm:"type:text" json:"-"`
}

type AdminLoginEvent struct {
	ID     uint64    `gorm:"primaryKey" json:"-"`
	At     time.Time `json:"at"`
	IP     string    `gorm:"size:64" json:"ip"`
	Result string    `gorm:"size:48" json:"result"`
}
