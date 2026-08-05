package handlers

import (
	"net/http"
	"time"

	"financetracker/internal/models"
	"financetracker/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type TransactionHandler struct {
	DB      *gorm.DB
	Service *service.TransactionService
}

type createTransactionRequest struct {
	CategoryName string  `json:"category_name" binding:"required"`
	Type         string  `json:"type" binding:"required,oneof=income expense"`
	Amount       float64 `json:"amount" binding:"required,gt=0"`
	Currency     string  `json:"currency"`      // optional, default "IDR"
	Note         string  `json:"note"`
}

func (h *TransactionHandler) Create(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	var req createTransactionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	cur := req.Currency
	if cur == "" {
		cur = "IDR"
	}

	tx, err := h.Service.CreateTransaction(userID, req.CategoryName, req.Type, req.Amount, req.Note, "app", cur)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create transaction"})
		return
	}

	c.JSON(http.StatusCreated, tx)
}

func (h *TransactionHandler) Delete(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	txID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid transaction id"})
		return
	}

	tx, err := h.Service.DeleteTransaction(userID, txID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "transaction not found"})
		return
	}

	c.JSON(http.StatusOK, tx)
}

type patchTransactionRequest struct {
	Amount float64 `json:"amount"`
	Note   string  `json:"note"`
}

func (h *TransactionHandler) Patch(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	txID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid transaction id"})
		return
	}

	var req patchTransactionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	tx, err := h.Service.UpdateTransaction(userID, txID, req.Amount, req.Note)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "transaction not found"})
		return
	}

	c.JSON(http.StatusOK, tx)
}

func (h *TransactionHandler) List(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	var transactions []models.Transaction
	query := h.DB.Preload("Category").Where("user_id = ?", userID).Order("created_at desc")

	if month := c.Query("month"); month != "" { // format: 2026-08
		if t, err := time.Parse("2006-01", month); err == nil {
			start := t
			end := t.AddDate(0, 1, 0)
			query = query.Where("created_at >= ? AND created_at < ?", start, end)
		}
	}

	if err := query.Find(&transactions).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch transactions"})
		return
	}

	c.JSON(http.StatusOK, transactions)
}

type categorySummary struct {
	CategoryName string  `json:"category_name"`
	Type         string  `json:"type"`
	Total        float64 `json:"total"`
}

func (h *TransactionHandler) Summary(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	month := c.Query("month")
	start := time.Now()
	if month != "" {
		if t, err := time.Parse("2006-01", month); err == nil {
			start = t
		}
	}
	start = time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)

	var results []categorySummary
	err := h.DB.Table("transactions").
		Select("categories.name as category_name, categories.type as type, SUM(transactions.amount) as total").
		Joins("JOIN categories ON categories.id = transactions.category_id").
		Where("transactions.user_id = ? AND transactions.created_at >= ? AND transactions.created_at < ?", userID, start, end).
		Group("categories.name, categories.type").
		Scan(&results).Error

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to compute summary"})
		return
	}

	var totalIncome, totalExpense float64
	for _, r := range results {
		if r.Type == "income" {
			totalIncome += r.Total
		} else {
			totalExpense += r.Total
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"month":         start.Format("2006-01"),
		"by_category":   results,
		"total_income":  totalIncome,
		"total_expense": totalExpense,
		"balance":       totalIncome - totalExpense,
	})
}
