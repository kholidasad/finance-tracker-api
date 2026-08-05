package handlers

import (
	"net/http"
	"time"

	"financetracker/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type BudgetHandler struct {
	DB        *gorm.DB
	Service   *service.BudgetService
	TxService *service.TransactionService
}

type setBudgetRequest struct {
	CategoryName string  `json:"category_name" binding:"required"`
	Limit        float64 `json:"limit" binding:"required,gt=0"`
	Month        string  `json:"month"` // optional, defaults to current month (YYYY-MM)
}

// Set creates or updates the spending limit for a category in a given month.
func (h *BudgetHandler) Set(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	var req setBudgetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	month := req.Month
	if month == "" {
		month = time.Now().UTC().Format("2006-01")
	}

	cat, err := h.TxService.FindOrCreateCategory(userID, req.CategoryName, "expense")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to resolve category"})
		return
	}

	b, err := h.Service.Set(userID, cat.ID, month, req.Limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to set budget"})
		return
	}
	b.Category = *cat

	c.JSON(http.StatusOK, b)
}

// List returns all budgets for the given month with current spending status.
// Query param: ?month=2026-08 (defaults to current month)
func (h *BudgetHandler) List(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	month := c.Query("month")
	if month == "" {
		month = time.Now().UTC().Format("2006-01")
	}

	statuses, err := h.Service.ListWithStatus(userID, month)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch budgets"})
		return
	}

	c.JSON(http.StatusOK, statuses)
}
