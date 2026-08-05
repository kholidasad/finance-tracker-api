package models

import (
	"time"

	"github.com/google/uuid"
)

type User struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Name         string    `json:"name"`
	Email        string    `gorm:"uniqueIndex;not null" json:"email"`
	PasswordHash string    `gorm:"not null" json:"-"`
	DiscordID    string    `gorm:"uniqueIndex" json:"discord_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type Category struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID    uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	Name      string    `gorm:"not null" json:"name"`
	Type      string    `gorm:"not null" json:"type"` // "income" or "expense"
	CreatedAt time.Time `json:"created_at"`
}

type Transaction struct {
	ID             uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID         uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	CategoryID     uuid.UUID `gorm:"type:uuid;not null;index" json:"category_id"`
	Category       Category  `gorm:"foreignKey:CategoryID" json:"category,omitempty"`
	Amount         float64   `gorm:"not null" json:"amount"`          // always stored in IDR
	OriginalAmount float64   `gorm:"not null;default:0" json:"original_amount"` // amount in original currency
	Currency       string    `gorm:"not null;default:IDR" json:"currency"`
	Note           string    `json:"note"`
	Source         string    `gorm:"not null;default:app" json:"source"` // "app" or "discord"
	CreatedAt      time.Time `json:"created_at"`
}

// RecurringTransaction is a template that the scheduler fires on a set frequency.
type RecurringTransaction struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID     uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	CategoryID uuid.UUID `gorm:"type:uuid;not null" json:"category_id"`
	Category   Category  `gorm:"foreignKey:CategoryID" json:"category,omitempty"`
	Amount     float64   `gorm:"not null" json:"amount"`
	Currency   string    `gorm:"not null;default:IDR" json:"currency"`
	Note       string    `json:"note"`
	Type       string    `gorm:"not null" json:"type"`      // income/expense
	Frequency  string    `gorm:"not null" json:"frequency"` // daily/weekly/monthly
	NextRun    time.Time `gorm:"not null" json:"next_run"`
	Active     bool      `gorm:"not null;default:true" json:"active"`
	CreatedAt  time.Time `json:"created_at"`
}

// SavingGoal tracks progress toward a financial target.
type SavingGoal struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID        uuid.UUID  `gorm:"type:uuid;not null;index" json:"user_id"`
	Name          string     `gorm:"not null" json:"name"`
	TargetAmount  float64    `gorm:"not null" json:"target_amount"`
	CurrentAmount float64    `gorm:"not null;default:0" json:"current_amount"`
	Currency      string     `gorm:"not null;default:IDR" json:"currency"`
	Deadline      *time.Time `json:"deadline,omitempty"`
	Achieved      bool       `gorm:"not null;default:false" json:"achieved"`
	CreatedAt     time.Time  `json:"created_at"`
}

// Budget defines a spending limit for a category within a calendar month.
// One budget per user+category+month combination (enforced by unique index).
type Budget struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID     uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_budget_ucm" json:"user_id"`
	CategoryID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_budget_ucm" json:"category_id"`
	Category   Category  `gorm:"foreignKey:CategoryID" json:"category,omitempty"`
	Limit      float64   `gorm:"not null" json:"limit"`
	Month      string    `gorm:"not null;uniqueIndex:idx_budget_ucm" json:"month"` // "2006-01" format
	CreatedAt  time.Time `json:"created_at"`
}
