package service

import (
	"errors"
	"strings"
	"time"

	"financetracker/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type SavingService struct {
	DB *gorm.DB
}

func NewSavingService(db *gorm.DB) *SavingService {
	return &SavingService{DB: db}
}

func (s *SavingService) Create(userID uuid.UUID, name string, target float64, cur string, deadline *time.Time) (*models.SavingGoal, error) {
	if cur == "" {
		cur = "IDR"
	}
	g := models.SavingGoal{
		UserID:       userID,
		Name:         strings.TrimSpace(name),
		TargetAmount: target,
		Currency:     strings.ToUpper(cur),
		Deadline:     deadline,
	}
	return &g, s.DB.Create(&g).Error
}

func (s *SavingService) List(userID uuid.UUID) ([]models.SavingGoal, error) {
	var goals []models.SavingGoal
	return goals, s.DB.Where("user_id = ?", userID).Order("created_at").Find(&goals).Error
}

// Contribute adds amount to a saving goal and marks it achieved if target is met.
func (s *SavingService) Contribute(userID, goalID uuid.UUID, amount float64) (*models.SavingGoal, error) {
	var g models.SavingGoal
	err := s.DB.Session(&gorm.Session{Logger: s.DB.Logger.LogMode(logger.Silent)}).
		Where("id = ? AND user_id = ?", goalID, userID).First(&g).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errors.New("goal tidak ditemukan")
	}
	if err != nil {
		return nil, err
	}
	g.CurrentAmount += amount
	if g.CurrentAmount >= g.TargetAmount {
		g.Achieved = true
	}
	return &g, s.DB.Save(&g).Error
}

// FindByNamePrefix finds the first goal whose name starts with the given prefix (case-insensitive).
func (s *SavingService) FindByNamePrefix(userID uuid.UUID, prefix string) (*models.SavingGoal, error) {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	var goals []models.SavingGoal
	if err := s.DB.Where("user_id = ?", userID).Find(&goals).Error; err != nil {
		return nil, err
	}
	for i := range goals {
		if strings.HasPrefix(strings.ToLower(goals[i].Name), prefix) {
			return &goals[i], nil
		}
	}
	return nil, errors.New("goal tidak ditemukan")
}

func (s *SavingService) Delete(userID, goalID uuid.UUID) error {
	var g models.SavingGoal
	err := s.DB.Session(&gorm.Session{Logger: s.DB.Logger.LogMode(logger.Silent)}).
		Where("id = ? AND user_id = ?", goalID, userID).First(&g).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errors.New("goal tidak ditemukan")
	}
	if err != nil {
		return err
	}
	return s.DB.Delete(&g).Error
}
