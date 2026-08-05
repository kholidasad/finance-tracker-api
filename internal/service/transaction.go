package service

import (
	"errors"
	"strings"

	"financetracker/internal/currency"
	"financetracker/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type TransactionService struct {
	DB *gorm.DB
}

func NewTransactionService(db *gorm.DB) *TransactionService {
	return &TransactionService{DB: db}
}

// FindOrCreateCategory finds a category by name (case-insensitive) for a user,
// creating it if it doesn't exist yet.
func (s *TransactionService) FindOrCreateCategory(userID uuid.UUID, name, txType string) (*models.Category, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return nil, errors.New("category name cannot be empty")
	}

	var category models.Category
	// silent session: a miss here is expected control flow (category doesn't
	// exist yet), not an actual error worth logging every time
	err := s.DB.Session(&gorm.Session{Logger: s.DB.Logger.LogMode(logger.Silent)}).
		Where("user_id = ? AND name = ?", userID, name).First(&category).Error
	if err == nil {
		return &category, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	category = models.Category{
		UserID: userID,
		Name:   name,
		Type:   txType,
	}
	if err := s.DB.Create(&category).Error; err != nil {
		return nil, err
	}
	return &category, nil
}

// CreateTransaction inserts a transaction, creating the category if needed.
// cur is the ISO 4217 currency code (e.g. "IDR", "USD"). originalAmount is the
// amount in that currency; Amount is always stored in IDR after conversion.
func (s *TransactionService) CreateTransaction(userID uuid.UUID, categoryName, txType string, originalAmt float64, note, source, cur string) (*models.Transaction, error) {
	category, err := s.FindOrCreateCategory(userID, categoryName, txType)
	if err != nil {
		return nil, err
	}

	if cur == "" {
		cur = "IDR"
	}
	idrAmount := currency.ToIDR(originalAmt, cur, 0)

	tx := models.Transaction{
		UserID:         userID,
		CategoryID:     category.ID,
		Amount:         idrAmount,
		OriginalAmount: originalAmt,
		Currency:       strings.ToUpper(cur),
		Note:           note,
		Source:         source,
	}
	if err := s.DB.Create(&tx).Error; err != nil {
		return nil, err
	}

	tx.Category = *category
	return &tx, nil
}

// DeleteTransaction removes a transaction by ID, verifying ownership first.
func (s *TransactionService) DeleteTransaction(userID, txID uuid.UUID) (*models.Transaction, error) {
	var tx models.Transaction
	if err := s.DB.Preload("Category").Where("id = ? AND user_id = ?", txID, userID).First(&tx).Error; err != nil {
		return nil, err
	}
	return &tx, s.DB.Delete(&tx).Error
}

// LastTransaction returns the most recent transaction for a user.
func (s *TransactionService) LastTransaction(userID uuid.UUID) (*models.Transaction, error) {
	var tx models.Transaction
	if err := s.DB.Preload("Category").Where("user_id = ?", userID).
		Order("created_at desc").First(&tx).Error; err != nil {
		return nil, err
	}
	return &tx, nil
}

// UpdateTransaction edits amount and/or note on a transaction the user owns.
func (s *TransactionService) UpdateTransaction(userID, txID uuid.UUID, amount float64, note string) (*models.Transaction, error) {
	var tx models.Transaction
	if err := s.DB.Preload("Category").Where("id = ? AND user_id = ?", txID, userID).First(&tx).Error; err != nil {
		return nil, err
	}
	if amount > 0 {
		tx.Amount = amount
		tx.OriginalAmount = amount
		tx.Currency = "IDR"
	}
	if note != "" {
		tx.Note = note
	}
	return &tx, s.DB.Save(&tx).Error
}

// CategoryNames returns the lowercase names of all categories a user already has.
// Passed to the AI parser so it reuses existing categories instead of creating
// near-duplicates like "makan" and "makanan".
func (s *TransactionService) CategoryNames(userID uuid.UUID) ([]string, error) {
	var categories []models.Category
	if err := s.DB.Where("user_id = ?", userID).Find(&categories).Error; err != nil {
		return nil, err
	}
	names := make([]string, len(categories))
	for i, c := range categories {
		names[i] = c.Name
	}
	return names, nil
}

// FindOrCreateCategoryFuzzy is like FindOrCreateCategory but first checks for a
// close match (typo-tolerant, edit distance <= 2) among the user's existing
// categories before creating a new one. This is the guard against typos like
// "mkn" creating a separate category from "makan".
func (s *TransactionService) FindOrCreateCategoryFuzzy(userID uuid.UUID, name, txType string) (*models.Category, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return nil, errors.New("category name cannot be empty")
	}

	var categories []models.Category
	if err := s.DB.Session(&gorm.Session{Logger: s.DB.Logger.LogMode(logger.Silent)}).
		Where("user_id = ?", userID).Find(&categories).Error; err != nil {
		return nil, err
	}

	for _, c := range categories {
		if c.Name == name {
			return &c, nil
		}
	}

	const maxDistance = 2
	for _, c := range categories {
		if levenshtein(c.Name, name) <= maxDistance {
			return &c, nil
		}
	}

	category := models.Category{UserID: userID, Name: name, Type: txType}
	if err := s.DB.Create(&category).Error; err != nil {
		return nil, err
	}
	return &category, nil
}

// CreateTransactionFuzzy is CreateTransaction using fuzzy category matching.
// Used by the AI-parsed Discord flow, where category names come from a model
// and small spelling variance is expected.
func (s *TransactionService) CreateTransactionFuzzy(userID uuid.UUID, categoryName, txType string, originalAmt float64, note, source, cur string) (*models.Transaction, error) {
	category, err := s.FindOrCreateCategoryFuzzy(userID, categoryName, txType)
	if err != nil {
		return nil, err
	}

	if cur == "" {
		cur = "IDR"
	}
	idrAmount := currency.ToIDR(originalAmt, cur, 0)

	tx := models.Transaction{
		UserID:         userID,
		CategoryID:     category.ID,
		Amount:         idrAmount,
		OriginalAmount: originalAmt,
		Currency:       strings.ToUpper(cur),
		Note:           note,
		Source:         source,
	}
	if err := s.DB.Create(&tx).Error; err != nil {
		return nil, err
	}

	tx.Category = *category
	return &tx, nil
}

// levenshtein computes edit distance between two strings, used for typo-tolerant
// category matching.
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)

	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}

	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			curr[j] = min3(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// UserByDiscordID looks up a user linked to a given Discord account.
func (s *TransactionService) UserByDiscordID(discordID string) (*models.User, error) {
	var user models.User
	if err := s.DB.Where("discord_id = ?", discordID).First(&user).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

// LinkDiscordAccount links a Discord user ID to an app account by email.
func (s *TransactionService) LinkDiscordAccount(email, discordID string) (*models.User, error) {
	var user models.User
	if err := s.DB.Where("email = ?", strings.ToLower(strings.TrimSpace(email))).First(&user).Error; err != nil {
		return nil, err
	}
	user.DiscordID = discordID
	if err := s.DB.Save(&user).Error; err != nil {
		return nil, err
	}
	return &user, nil
}
