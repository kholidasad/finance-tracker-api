package handlers

import (
	"net/http"

	"financetracker/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type RecurringHandler struct {
	Service   *service.RecurringService
	TxService *service.TransactionService
}

type createRecurringRequest struct {
	CategoryName string  `json:"category_name" binding:"required"`
	Type         string  `json:"type" binding:"required,oneof=income expense"`
	Amount       float64 `json:"amount" binding:"required,gt=0"`
	Currency     string  `json:"currency"`
	Note         string  `json:"note"`
	Frequency    string  `json:"frequency" binding:"required,oneof=daily weekly monthly"`
}

func (h *RecurringHandler) Create(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	var req createRecurringRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	r, err := h.Service.Create(userID, req.CategoryName, req.Type, req.Amount, req.Currency, req.Note, req.Frequency, h.TxService)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, r)
}

func (h *RecurringHandler) List(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	rs, err := h.Service.List(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch recurring transactions"})
		return
	}

	c.JSON(http.StatusOK, rs)
}

func (h *RecurringHandler) Delete(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	if err := h.Service.Delete(userID, id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "deleted"})
}
