package handlers

import (
	"net/http"
	"time"

	"financetracker/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type SavingHandler struct {
	Service *service.SavingService
}

type createGoalRequest struct {
	Name         string  `json:"name" binding:"required"`
	TargetAmount float64 `json:"target_amount" binding:"required,gt=0"`
	Currency     string  `json:"currency"`
	Deadline     string  `json:"deadline"` // optional, "2026-12-31"
}

func (h *SavingHandler) Create(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	var req createGoalRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var deadline *time.Time
	if req.Deadline != "" {
		t, err := time.Parse("2006-01-02", req.Deadline)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "format deadline harus YYYY-MM-DD"})
			return
		}
		deadline = &t
	}

	goal, err := h.Service.Create(userID, req.Name, req.TargetAmount, req.Currency, deadline)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create goal"})
		return
	}

	c.JSON(http.StatusCreated, goal)
}

func (h *SavingHandler) List(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	goals, err := h.Service.List(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch goals"})
		return
	}

	c.JSON(http.StatusOK, goals)
}

type contributeRequest struct {
	Amount float64 `json:"amount" binding:"required,gt=0"`
}

func (h *SavingHandler) Contribute(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	goalID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid goal id"})
		return
	}

	var req contributeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	goal, err := h.Service.Contribute(userID, goalID, req.Amount)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, goal)
}

func (h *SavingHandler) Delete(c *gin.Context) {
	userID := c.MustGet("userID").(uuid.UUID)

	goalID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid goal id"})
		return
	}

	if err := h.Service.Delete(userID, goalID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "deleted"})
}
