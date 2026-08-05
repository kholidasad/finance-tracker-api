package service

import (
	"errors"
	"time"

	"financetracker/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type BudgetService struct {
	DB *gorm.DB
}

func NewBudgetService(db *gorm.DB) *BudgetService {
	return &BudgetService{DB: db}
}

type BudgetStatus struct {
	models.Budget
	Spent     float64 `json:"spent"`
	Remaining float64 `json:"remaining"`
	Percent   float64 `json:"percent"`
	IsOver    bool    `json:"is_over"`
}

// Set creates or replaces the budget limit for a user's category in a given month.
func (s *BudgetService) Set(userID, categoryID uuid.UUID, month string, limit float64) (*models.Budget, error) {
	var b models.Budget
	err := s.DB.Session(&gorm.Session{Logger: s.DB.Logger.LogMode(logger.Silent)}).
		Where("user_id = ? AND category_id = ? AND month = ?", userID, categoryID, month).
		First(&b).Error
	if err == nil {
		b.Limit = limit
		return &b, s.DB.Save(&b).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	b = models.Budget{UserID: userID, CategoryID: categoryID, Month: month, Limit: limit}
	return &b, s.DB.Create(&b).Error
}

// ListWithStatus returns all budgets for a user+month annotated with current spending.
func (s *BudgetService) ListWithStatus(userID uuid.UUID, month string) ([]BudgetStatus, error) {
	var budgets []models.Budget
	if err := s.DB.Preload("Category").
		Where("user_id = ? AND month = ?", userID, month).
		Find(&budgets).Error; err != nil {
		return nil, err
	}

	t, err := time.Parse("2006-01", month)
	if err != nil {
		return nil, err
	}
	start, end := t, t.AddDate(0, 1, 0)

	type spentRow struct {
		CategoryID uuid.UUID
		Total      float64
	}
	var rows []spentRow
	s.DB.Table("transactions").
		Select("category_id, SUM(amount) as total").
		Where("user_id = ? AND created_at >= ? AND created_at < ?", userID, start, end).
		Group("category_id").
		Scan(&rows)

	spentMap := make(map[uuid.UUID]float64, len(rows))
	for _, r := range rows {
		spentMap[r.CategoryID] = r.Total
	}

	result := make([]BudgetStatus, len(budgets))
	for i, b := range budgets {
		spent := spentMap[b.CategoryID]
		pct := 0.0
		if b.Limit > 0 {
			pct = spent / b.Limit * 100
		}
		result[i] = BudgetStatus{
			Budget:    b,
			Spent:     spent,
			Remaining: b.Limit - spent,
			Percent:   pct,
			IsOver:    spent > b.Limit,
		}
	}
	return result, nil
}
