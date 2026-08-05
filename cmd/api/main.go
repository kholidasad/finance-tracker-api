package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"financetracker/internal/config"
	"financetracker/internal/database"
	"financetracker/internal/handlers"
	"financetracker/internal/middleware"
	"financetracker/internal/service"

	"github.com/gin-gonic/gin"
)

func main() {
	cfg := config.Load()
	db := database.Connect(cfg)

	txService := service.NewTransactionService(db)
	budgetService := service.NewBudgetService(db)
	recurService := service.NewRecurringService(db)
	savingService := service.NewSavingService(db)

	authHandler := &handlers.AuthHandler{DB: db, JWTSecret: cfg.JWTSecret}
	categoryHandler := &handlers.CategoryHandler{DB: db}
	transactionHandler := &handlers.TransactionHandler{DB: db, Service: txService}
	budgetHandler := &handlers.BudgetHandler{DB: db, Service: budgetService, TxService: txService}
	recurringHandler := &handlers.RecurringHandler{Service: recurService, TxService: txService}
	savingHandler := &handlers.SavingHandler{Service: savingService}

	r := gin.Default()

	// Limit request body to 1 MB to prevent resource exhaustion.
	r.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		c.Next()
	})

	// Auth routes — rate limited to 10 requests/minute per IP to prevent brute force.
	authLimiter := middleware.NewIPRateLimiter(10, time.Minute)
	auth := r.Group("/auth")
	auth.Use(authLimiter.Middleware())
	{
		auth.POST("/register", authHandler.Register)
		auth.POST("/login", authHandler.Login)
		auth.POST("/refresh", authHandler.RefreshToken)
	}

	protected := r.Group("/")
	protected.Use(middleware.AuthRequired(cfg.JWTSecret))
	{
		protected.GET("/me", authHandler.Me)

		protected.GET("/categories", categoryHandler.List)
		protected.POST("/categories", categoryHandler.Create)

		protected.POST("/transactions", transactionHandler.Create)
		protected.GET("/transactions", transactionHandler.List)
		protected.GET("/transactions/summary", transactionHandler.Summary)
		protected.DELETE("/transactions/:id", transactionHandler.Delete)
		protected.PATCH("/transactions/:id", transactionHandler.Patch)

		protected.POST("/budgets", budgetHandler.Set)
		protected.GET("/budgets", budgetHandler.List)

		protected.POST("/recurring", recurringHandler.Create)
		protected.GET("/recurring", recurringHandler.List)
		protected.DELETE("/recurring/:id", recurringHandler.Delete)

		protected.POST("/goals", savingHandler.Create)
		protected.GET("/goals", savingHandler.List)
		protected.PATCH("/goals/:id/contribute", savingHandler.Contribute)
		protected.DELETE("/goals/:id", savingHandler.Delete)
	}

	srv := &http.Server{
		Addr:    ":" + cfg.Port,
		Handler: r,
	}

	go func() {
		log.Println("api server running on :" + cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server failed: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("shutting down server...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Fatalf("server forced to shutdown: %v", err)
	}
	log.Println("server stopped")
}
