package service

import (
	"errors"
	"time"

	"financetracker/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type RecurringService struct {
	DB *gorm.DB
}

func NewRecurringService(db *gorm.DB) *RecurringService {
	return &RecurringService{DB: db}
}

// Create adds a new recurring transaction template.
// frequency must be "daily", "weekly", or "monthly".
func (s *RecurringService) Create(userID uuid.UUID, categoryName, txType string, amount float64, cur, note, frequency string, txService *TransactionService) (*models.RecurringTransaction, error) {
	cat, err := txService.FindOrCreateCategory(userID, categoryName, txType)
	if err != nil {
		return nil, err
	}

	if cur == "" {
		cur = "IDR"
	}

	var nextRun time.Time
	now := time.Now().UTC()
	switch frequency {
	case "daily":
		nextRun = now.AddDate(0, 0, 1)
	case "weekly":
		nextRun = now.AddDate(0, 0, 7)
	case "monthly":
		nextRun = now.AddDate(0, 1, 0)
	default:
		return nil, errors.New("frequency harus daily, weekly, atau monthly")
	}

	r := models.RecurringTransaction{
		UserID:     userID,
		CategoryID: cat.ID,
		Amount:     amount,
		Currency:   cur,
		Note:       note,
		Type:       txType,
		Frequency:  frequency,
		NextRun:    nextRun,
		Active:     true,
	}
	if err := s.DB.Create(&r).Error; err != nil {
		return nil, err
	}
	r.Category = *cat
	return &r, nil
}

// List returns all active recurring transactions for a user.
func (s *RecurringService) List(userID uuid.UUID) ([]models.RecurringTransaction, error) {
	var rs []models.RecurringTransaction
	return rs, s.DB.Preload("Category").
		Where("user_id = ? AND active = true", userID).
		Order("created_at").
		Find(&rs).Error
}

// Delete removes a recurring transaction (verifies ownership).
func (s *RecurringService) Delete(userID, id uuid.UUID) error {
	var r models.RecurringTransaction
	err := s.DB.Session(&gorm.Session{Logger: s.DB.Logger.LogMode(logger.Silent)}).
		Where("id = ? AND user_id = ?", id, userID).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errors.New("tidak ditemukan")
	}
	if err != nil {
		return err
	}
	return s.DB.Delete(&r).Error
}

// ProcessDue finds all due recurring transactions, creates the actual
// transactions, and updates NextRun. Returns a map of userID → created txs
// so callers can notify users.
func (s *RecurringService) ProcessDue(txService *TransactionService) (map[uuid.UUID][]*models.Transaction, error) {
	var due []models.RecurringTransaction
	if err := s.DB.Preload("Category").
		Where("active = true AND next_run <= ?", time.Now().UTC()).
		Find(&due).Error; err != nil {
		return nil, err
	}

	result := make(map[uuid.UUID][]*models.Transaction)
	for i := range due {
		r := &due[i]
		tx, err := txService.CreateTransactionFuzzy(r.UserID, r.Category.Name, r.Type, r.Amount, r.Note, "recurring", r.Currency)
		if err != nil {
			continue
		}
		result[r.UserID] = append(result[r.UserID], tx)

		// advance next_run by one period
		switch r.Frequency {
		case "daily":
			r.NextRun = r.NextRun.AddDate(0, 0, 1)
		case "weekly":
			r.NextRun = r.NextRun.AddDate(0, 0, 7)
		case "monthly":
			r.NextRun = r.NextRun.AddDate(0, 1, 0)
		}
		s.DB.Save(r)
	}
	return result, nil
}
