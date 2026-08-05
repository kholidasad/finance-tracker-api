package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"financetracker/internal/ai"
	"financetracker/internal/config"
	"financetracker/internal/database"
	"financetracker/internal/service"

	"github.com/bwmarrin/discordgo"
	"github.com/google/uuid"
)

const (
	rateLimitMax    = 5
	rateLimitWindow = time.Minute
)

var (
	reAmountMil = regexp.MustCompile(`(?i)(\d+)\s*(?:miliar|milyar)\b`)
	reAmountJt  = regexp.MustCompile(`(?i)(\d+)\s*(?:jt|juta)\b`)
	reAmountRb  = regexp.MustCompile(`(?i)(\d+)\s*(?:rb|ribu)\b`)
	reAmountK   = regexp.MustCompile(`(?i)(\d+)\s*k\b`)
)

// normalizeAmountText converts Indonesian amount shorthand to full numbers
// before sending to the AI, so the small LLM doesn't have to guess.
// e.g. "500K" → "500000", "5jt" → "5000000", "25rb" → "25000"
func normalizeAmountText(text string) string {
	multiply := func(re *regexp.Regexp, factor float64, s string) string {
		return re.ReplaceAllStringFunc(s, func(match string) string {
			sub := re.FindStringSubmatch(match)
			if len(sub) < 2 {
				return match
			}
			n, err := strconv.ParseFloat(sub[1], 64)
			if err != nil {
				return match
			}
			return fmt.Sprintf("%.0f", n*factor)
		})
	}
	text = multiply(reAmountMil, 1_000_000_000, text)
	text = multiply(reAmountJt, 1_000_000, text)
	text = multiply(reAmountRb, 1_000, text)
	text = multiply(reAmountK, 1_000, text)
	return text
}

type userBucket struct {
	count       int
	windowStart time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*userBucket
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: make(map[string]*userBucket)}
}

// allow returns true if the user is within the rate limit, false if exceeded.
func (r *rateLimiter) allow(userID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	b, ok := r.buckets[userID]
	if !ok || now.Sub(b.windowStart) >= rateLimitWindow {
		r.buckets[userID] = &userBucket{count: 1, windowStart: now}
		return true
	}
	if b.count >= rateLimitMax {
		return false
	}
	b.count++
	return true
}

// resetIn returns how many seconds are left until the user's window resets.
func (r *rateLimiter) resetIn(userID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.buckets[userID]
	if !ok {
		return 0
	}
	remaining := rateLimitWindow - time.Since(b.windowStart)
	if remaining < 0 {
		return 0
	}
	return int(remaining.Seconds()) + 1
}

// guard rails applied to whatever the AI returns, so a bad model output never
// silently writes garbage into the database
const (
	minAmount = 100.0
	maxAmount = 1_000_000_000.0
)

func main() {
	cfg := config.Load()
	if cfg.DiscordToken == "" {
		log.Fatal("DISCORD_BOT_TOKEN is not set")
	}

	db := database.Connect(cfg)
	txService := service.NewTransactionService(db)

	var aiClient *ai.Client
	if cfg.GroqAPIKey != "" {
		aiClient = ai.NewClient(cfg.GroqAPIKey, cfg.GroqModel)
		log.Println("AI-parsed transactions enabled (!catat) using model", cfg.GroqModel)
	} else {
		log.Println("GROQ_API_KEY not set, !catat will be disabled, only !in/!out available")
	}

	dg, err := discordgo.New("Bot " + cfg.DiscordToken)
	if err != nil {
		log.Fatalf("failed to create discord session: %v", err)
	}

	dg.Identify.Intents = discordgo.IntentsGuildMessages | discordgo.IntentsMessageContent | discordgo.IntentsDirectMessages

	rl := newRateLimiter()
	dg.AddHandler(func(s *discordgo.Session, m *discordgo.MessageCreate) {
		handleMessage(s, m, txService, aiClient, rl)
	})

	if err := dg.Open(); err != nil {
		log.Fatalf("failed to open discord connection: %v", err)
	}
	defer dg.Close()

	log.Println("discord bot is running, press ctrl+c to exit")
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
}

func handleMessage(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, aiClient *ai.Client, rl *rateLimiter) {
	if m.Author.Bot {
		return
	}

	content := strings.TrimSpace(m.Content)
	if !strings.HasPrefix(content, "!") {
		return
	}

	if msg := checkInput(content); msg != "" {
		s.ChannelMessageSend(m.ChannelID, msg)
		return
	}

	if !rl.allow(m.Author.ID) {
		secs := rl.resetIn(m.Author.ID)
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("kamu udah kirim %d perintah dalam 1 menit, coba lagi dalam %d detik", rateLimitMax, secs))
		return
	}

	fields := strings.Fields(content)
	command := strings.ToLower(fields[0])

	switch command {
	case "!link":
		handleLink(s, m, txService, fields)
	case "!in", "!out":
		handleManualTransaction(s, m, txService, aiClient, command, fields)
	case "!catat":
		handleAITransaction(s, m, txService, aiClient, content)
	case "!help":
		s.ChannelMessageSend(m.ChannelID, helpText())
	default:
		s.ChannelMessageSend(m.ChannelID, "perintah tidak dikenal. Ketik `!help` untuk melihat perintah yang tersedia")
	}
}

func handleLink(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, fields []string) {
	if len(fields) < 2 {
		s.ChannelMessageSend(m.ChannelID, "format: `!link emailkamu@example.com`")
		return
	}

	user, err := txService.LinkDiscordAccount(fields[1], m.Author.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "gagal link akun, pastikan email sudah terdaftar di app")
		return
	}

	s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("akun Discord kamu berhasil dihubungkan ke %s", user.Email))
}

// handleManualTransaction: nominal dan tipe (income/expense) selalu dari input
// manual apa adanya - itu yang bikin ini "manual", nggak dipercayakan ke AI.
// Kategori/note-nya dibaca pakai AI (lihat resolveCategoryAndNote) supaya
// "!out 2500 beli jajan" ngerti "beli" itu kata kerja, bukan kategori. Kalau AI
// nggak available, otomatis fallback ke kata pertama = kategori (behavior lama).
func handleManualTransaction(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, aiClient *ai.Client, command string, fields []string) {
	user, err := txService.UserByDiscordID(m.Author.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "akun kamu belum terhubung, ketik `!link emailkamu@example.com` dulu")
		return
	}

	if len(fields) < 3 {
		s.ChannelMessageSend(m.ChannelID, "format: `!out 25000 makan kopi pagi` atau `!in 500000 gaji`")
		return
	}

	amount, err := strconv.ParseFloat(fields[1], 64)
	if err != nil || amount < minAmount || amount > maxAmount {
		s.ChannelMessageSend(m.ChannelID, "jumlah tidak valid, contoh: `!out 25000 makan kopi pagi`. Nominal harus angka penuh, buat singkatan kayak 25k pakai `!catat` aja")
		return
	}

	txType := "expense"
	if command == "!in" {
		txType = "income"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	categoryName, note := resolveCategoryAndNote(ctx, aiClient, txService, user.ID, strings.Join(fields[2:], " "))
	if categoryName == "" {
		s.ChannelMessageSend(m.ChannelID, "kategori nggak kedeteksi, coba: `!out 2500 jajan sore`")
		return
	}

	tx, err := txService.CreateTransactionFuzzy(user.ID, categoryName, txType, amount, note, "discord")
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "gagal menyimpan transaksi")
		return
	}

	verb := "pengeluaran"
	if txType == "income" {
		verb = "pemasukan"
	}
	noteSuffix := ""
	if tx.Note != "" {
		noteSuffix = fmt.Sprintf(" (%s)", tx.Note)
	}
	s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("tercatat %s: Rp%.0f untuk %s%s", verb, tx.Amount, tx.Category.Name, noteSuffix))
}

// resolveCategoryAndNote uses the AI parser to read the category out of free text
// after the amount, e.g. "beli jajan" -> category "jajan". Falls back to "first
// word = category" if the AI is unavailable, fails, or can't confidently extract
// a category - so !out/!in always resolve to something instead of erroring out.
func resolveCategoryAndNote(ctx context.Context, aiClient *ai.Client, txService *service.TransactionService, userID uuid.UUID, text string) (category, note string) {
	if aiClient != nil {
		existingCategories, err := txService.CategoryNames(userID)
		if err == nil {
			parsed, err := aiClient.ParseTransaction(ctx, text, existingCategories)
			if err == nil && parsed.Valid && strings.TrimSpace(parsed.Category) != "" {
				return strings.ToLower(strings.TrimSpace(parsed.Category)), parsed.Note
			}
		}
	}

	words := strings.Fields(text)
	if len(words) == 0 {
		return "", ""
	}
	return words[0], strings.Join(words[1:], " ")
}

// handleAITransaction is the free-form flow: !catat beli kopi 25k
// The model does the extraction, then every field gets re-validated in Go
// before anything touches the database.
func handleAITransaction(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, aiClient *ai.Client, content string) {
	if aiClient == nil {
		s.ChannelMessageSend(m.ChannelID, "fitur AI belum diaktifkan (GROQ_API_KEY belum di-set), pakai format manual: `!out 25000 makan kopi`")
		return
	}

	user, err := txService.UserByDiscordID(m.Author.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "akun kamu belum terhubung, ketik `!link emailkamu@example.com` dulu")
		return
	}

	text := normalizeAmountText(strings.TrimSpace(strings.TrimPrefix(content, "!catat")))
	if text == "" {
		s.ChannelMessageSend(m.ChannelID, "format: `!catat <ceritain transaksinya>`, contoh: `!catat beli kopi 25k`")
		return
	}

	existingCategories, err := txService.CategoryNames(user.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "gagal ambil daftar kategori")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	parsed, err := aiClient.ParseTransaction(ctx, text, existingCategories)
	if err != nil {
		log.Printf("ai parse error: %v", err)
		s.ChannelMessageSend(m.ChannelID, "AI lagi bermasalah, coba lagi sebentar atau pakai format manual: `!out 25000 makan kopi`")
		return
	}

	if !parsed.Valid {
		reason := parsed.Reason
		if reason == "" {
			reason = "nggak kedeteksi sebagai transaksi yang jelas"
		}
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("nggak dicatat: %s. Coba lebih spesifik, contoh: `!catat beli kopi 25k`", reason))
		return
	}

	// guard rails — never trust model output blindly
	if parsed.Type != "income" && parsed.Type != "expense" {
		parsed.Type = "expense"
	}
	if parsed.Amount < minAmount || parsed.Amount > maxAmount {
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("nominal Rp%.0f kelihatannya nggak wajar, coba tulis ulang lebih jelas", parsed.Amount))
		return
	}
	category := strings.TrimSpace(strings.ToLower(parsed.Category))
	if category == "" || len(category) > 30 {
		s.ChannelMessageSend(m.ChannelID, "kategori nggak kedeteksi, coba tulis ulang, misal: `!catat beli kopi 25k`")
		return
	}

	tx, err := txService.CreateTransactionFuzzy(user.ID, category, parsed.Type, parsed.Amount, parsed.Note, "discord")
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "gagal menyimpan transaksi")
		return
	}

	verb := "pengeluaran"
	if parsed.Type == "income" {
		verb = "pemasukan"
	}
	noteSuffix := ""
	if tx.Note != "" {
		noteSuffix = fmt.Sprintf(" (%s)", tx.Note)
	}
	s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("tercatat %s: Rp%.0f untuk %s%s", verb, tx.Amount, tx.Category.Name, noteSuffix))
}

func helpText() string {
	return "**perintah yang tersedia:**\n" +
		"`!link email` - hubungkan akun Discord ke akun app\n" +
		"`!catat beli kopi 25k` - catat transaksi pakai bahasa bebas, AI yang deteksi kategori & nominal\n" +
		"`!out 25000 makan kopi pagi` - catat pengeluaran manual (nominal harus angka penuh)\n" +
		"`!in 500000 gaji` - catat pemasukan manual"
}