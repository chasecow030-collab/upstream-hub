package storage

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type UpstreamAnnouncements struct{ db *gorm.DB }

func NewUpstreamAnnouncements(db *gorm.DB) *UpstreamAnnouncements {
	return &UpstreamAnnouncements{db: db}
}

func (r *UpstreamAnnouncements) ListLatest(limit int) ([]UpstreamAnnouncement, error) {
	if limit <= 0 {
		limit = 20
	}
	var list []UpstreamAnnouncement
	if err := r.db.Order("first_seen_at DESC").Limit(limit).Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

func (r *UpstreamAnnouncements) CountByChannel(channelID uint) (int64, error) {
	var n int64
	if err := r.db.Model(&UpstreamAnnouncement{}).Where("channel_id = ?", channelID).Count(&n).Error; err != nil {
		return 0, err
	}
	return n, nil
}

func (r *UpstreamAnnouncements) Sync(channelID uint, list []UpstreamAnnouncement) ([]UpstreamAnnouncement, error) {
	if len(list) == 0 {
		return nil, nil
	}
	now := time.Now()
	newItems := make([]UpstreamAnnouncement, 0, len(list))
	for i := range list {
		item := list[i]
		item.ChannelID = channelID
		if item.FirstSeenAt.IsZero() {
			item.FirstSeenAt = now
		}
		res := r.db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "channel_id"}, {Name: "source_key"}},
			DoNothing: true,
		}).Create(&item)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected > 0 {
			newItems = append(newItems, item)
		}
	}
	return newItems, nil
}

func (r *UpstreamAnnouncements) Exists(channelID uint, sourceKey string) (bool, error) {
	var n int64
	if err := r.db.Model(&UpstreamAnnouncement{}).
		Where("channel_id = ? AND source_key = ?", channelID, sourceKey).
		Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}
