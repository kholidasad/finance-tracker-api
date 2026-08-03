package main

import (
	"log"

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

	authHandler := &handlers.AuthHandler{DB: db, JWTSecret: cfg.JWTSecret}
	categoryHandler := &handlers.CategoryHandler{DB: db}
	transactionHandler := &handlers.TransactionHandler{DB: db, Service: txService}

	r := gin.Default()

	r.POST("/auth/register", authHandler.Register)
	r.POST("/auth/login", authHandler.Login)

	authGroup := r.Group("/")
	authGroup.Use(middleware.AuthRequired(cfg.JWTSecret))
	{
		authGroup.GET("/categories", categoryHandler.List)
		authGroup.POST("/categories", categoryHandler.Create)

		authGroup.POST("/transactions", transactionHandler.Create)
		authGroup.GET("/transactions", transactionHandler.List)
		authGroup.GET("/transactions/summary", transactionHandler.Summary)
	}

	log.Println("api server running on :" + cfg.Port)
	if err := r.Run(":" + cfg.Port); err != nil {
		log.Fatalf("server failed: %v", err)
	}
}
