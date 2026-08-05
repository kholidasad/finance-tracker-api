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
	"financetracker/internal/currency"
	"financetracker/internal/database"
	"financetracker/internal/models"
	"financetracker/internal/service"

	"github.com/bwmarrin/discordgo"
	"github.com/google/uuid"
	"gorm.io/gorm"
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
	budgetService := service.NewBudgetService(db)
	recurService := service.NewRecurringService(db)
	savingService := service.NewSavingService(db)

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
		handleMessage(s, m, txService, budgetService, recurService, savingService, aiClient, rl)
	})

	if err := dg.Open(); err != nil {
		log.Fatalf("failed to open discord connection: %v", err)
	}
	defer dg.Close()

	startScheduler(dg, db, txService, budgetService, recurService)

	log.Println("discord bot is running, press ctrl+c to exit")
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
}

func handleMessage(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, budgetService *service.BudgetService, recurService *service.RecurringService, savingService *service.SavingService, aiClient *ai.Client, rl *rateLimiter) {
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
		handleManualTransaction(s, m, txService, budgetService, aiClient, command, fields)
	case "!catat":
		handleAITransaction(s, m, txService, budgetService, aiClient, content)
	case "!hapus":
		handleHapus(s, m, txService)
	case "!budget":
		handleBudget(s, m, txService, budgetService, fields)
	case "!rutin":
		handleRutin(s, m, txService, recurService, fields)
	case "!tabungan":
		handleTabungan(s, m, txService, savingService, fields)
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
func handleManualTransaction(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, budgetService *service.BudgetService, aiClient *ai.Client, command string, fields []string) {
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

	tx, err := txService.CreateTransactionFuzzy(user.ID, categoryName, txType, amount, note, "discord", "IDR")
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
	checkBudgetAlert(s, m.ChannelID, budgetService, user.ID, tx.CategoryID)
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
func handleAITransaction(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, budgetService *service.BudgetService, aiClient *ai.Client, content string) {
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
	cur := strings.ToUpper(strings.TrimSpace(parsed.Currency))
	if cur == "" {
		cur = "IDR"
	}
	idrAmount := currency.ToIDR(parsed.Amount, cur, 0)
	if idrAmount < minAmount || idrAmount > maxAmount {
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("nominal Rp%.0f kelihatannya nggak wajar, coba tulis ulang lebih jelas", idrAmount))
		return
	}
	category := strings.TrimSpace(strings.ToLower(parsed.Category))
	if category == "" || len(category) > 30 {
		s.ChannelMessageSend(m.ChannelID, "kategori nggak kedeteksi, coba tulis ulang, misal: `!catat beli kopi 25k`")
		return
	}

	tx, err := txService.CreateTransactionFuzzy(user.ID, category, parsed.Type, parsed.Amount, parsed.Note, "discord", cur)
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
	amountStr := fmt.Sprintf("Rp%.0f", tx.Amount)
	if cur != "IDR" {
		amountStr = fmt.Sprintf("%.2f %s (Rp%.0f)", parsed.Amount, cur, tx.Amount)
	}
	s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("tercatat %s: %s untuk %s%s", verb, amountStr, tx.Category.Name, noteSuffix))
	checkBudgetAlert(s, m.ChannelID, budgetService, user.ID, tx.CategoryID)
}

var bulanIndo = [...]string{"", "Januari", "Februari", "Maret", "April", "Mei", "Juni", "Juli", "Agustus", "September", "Oktober", "November", "Desember"}

func progressBar(pct float64, width int) string {
	filled := min(int(pct/100*float64(width)), width)
	return strings.Repeat("▓", filled) + strings.Repeat("░", width-filled)
}

func budgetEmoji(status service.BudgetStatus) string {
	switch {
	case status.IsOver:
		return "🔴"
	case status.Percent >= 80:
		return "🟡"
	default:
		return "🟢"
	}
}

// handleBudget handles:
//   - !budget           → show current month status
//   - !budget set <kategori> <limit>  → set/update budget
func handleBudget(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, budgetService *service.BudgetService, fields []string) {
	user, err := txService.UserByDiscordID(m.Author.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "akun kamu belum terhubung, ketik `!link emailkamu@example.com` dulu")
		return
	}

	month := time.Now().UTC().Format("2006-01")

	// !budget set <kategori> <limit>
	if len(fields) >= 4 && strings.ToLower(fields[1]) == "set" {
		rawAmount := normalizeAmountText(fields[3])
		limit, err := strconv.ParseFloat(rawAmount, 64)
		if err != nil || limit < minAmount || limit > maxAmount {
			s.ChannelMessageSend(m.ChannelID, "nominal tidak valid, contoh: `!budget set makan 500000` atau `!budget set makan 500K`")
			return
		}

		categoryName := strings.ToLower(fields[2])
		cat, err := txService.FindOrCreateCategory(user.ID, categoryName, "expense")
		if err != nil {
			s.ChannelMessageSend(m.ChannelID, "gagal menyimpan kategori")
			return
		}

		b, err := budgetService.Set(user.ID, cat.ID, month, limit)
		if err != nil {
			s.ChannelMessageSend(m.ChannelID, "gagal menyimpan budget")
			return
		}
		_ = b

		t, _ := time.Parse("2006-01", month)
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf(
			"budget **%s** untuk %s %d diset ke **Rp%.0f**",
			cat.Name, bulanIndo[t.Month()], t.Year(), limit,
		))
		return
	}

	// !budget → show status
	statuses, err := budgetService.ListWithStatus(user.ID, month)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "gagal mengambil data budget")
		return
	}

	t, _ := time.Parse("2006-01", month)
	if len(statuses) == 0 {
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf(
			"belum ada budget untuk %s %d. Set dulu pakai `!budget set <kategori> <limit>`",
			bulanIndo[t.Month()], t.Year(),
		))
		return
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📊 **Budget %s %d**\n", bulanIndo[t.Month()], t.Year())
	var totalLimit, totalSpent float64
	for _, st := range statuses {
		totalLimit += st.Limit
		totalSpent += st.Spent

		overNote := ""
		if st.IsOver {
			overNote = " **OVER!**"
		}
		fmt.Fprintf(&sb,
			"\n%s **%s**\n`%s` %.0f%%\nRp%.0f / Rp%.0f%s\n",
			budgetEmoji(st),
			st.Category.Name,
			progressBar(st.Percent, 12),
			st.Percent,
			st.Spent,
			st.Limit,
			overNote,
		)
	}
	msg := sb.String()

	totalPct := 0.0
	if totalLimit > 0 {
		totalPct = totalSpent / totalLimit * 100
	}
	msg += fmt.Sprintf("\n━━━━━━━━━━━━━━\n**Total:** Rp%.0f / Rp%.0f (%.0f%%)", totalSpent, totalLimit, totalPct)

	s.ChannelMessageSend(m.ChannelID, msg)
}

// checkBudgetAlert sends a warning if spending for a category has hit 80% or exceeded its budget.
func checkBudgetAlert(s *discordgo.Session, channelID string, budgetService *service.BudgetService, userID, categoryID uuid.UUID) {
	month := time.Now().UTC().Format("2006-01")
	statuses, err := budgetService.ListWithStatus(userID, month)
	if err != nil {
		return
	}
	for _, st := range statuses {
		if st.CategoryID != categoryID {
			continue
		}
		if st.IsOver {
			s.ChannelMessageSend(channelID, fmt.Sprintf(
				"🔴 **Budget alert!** Budget **%s** bulan ini sudah **melebihi limit** (%.0f%% — Rp%.0f / Rp%.0f)",
				st.Category.Name, st.Percent, st.Spent, st.Limit,
			))
		} else if st.Percent >= 80 {
			s.ChannelMessageSend(channelID, fmt.Sprintf(
				"🟡 **Budget alert!** Budget **%s** sudah **%.0f%%** (Rp%.0f / Rp%.0f)",
				st.Category.Name, st.Percent, st.Spent, st.Limit,
			))
		}
		break
	}
}

// handleHapus deletes the user's most recent transaction.
func handleHapus(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService) {
	user, err := txService.UserByDiscordID(m.Author.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "akun kamu belum terhubung, ketik `!link emailkamu@example.com` dulu")
		return
	}

	last, err := txService.LastTransaction(user.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "belum ada transaksi yang bisa dihapus")
		return
	}

	deleted, err := txService.DeleteTransaction(user.ID, last.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "gagal menghapus transaksi")
		return
	}

	verb := "pengeluaran"
	if deleted.Category.Type == "income" {
		verb = "pemasukan"
	}
	s.ChannelMessageSend(m.ChannelID, fmt.Sprintf(
		"🗑️ dihapus — %s Rp%.0f untuk **%s** (%s)",
		verb, deleted.Amount, deleted.Category.Name, deleted.CreatedAt.Format("02 Jan 15:04"),
	))
}

// handleRutin handles:
//   - !rutin                               → list active recurring
//   - !rutin tambah <kat> <amount> <freq>  → add recurring (freq: harian/mingguan/bulanan)
//   - !rutin hapus <nomor>                 → remove by list index
func handleRutin(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, recurService *service.RecurringService, fields []string) {
	user, err := txService.UserByDiscordID(m.Author.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "akun kamu belum terhubung, ketik `!link emailkamu@example.com` dulu")
		return
	}

	if len(fields) >= 5 && strings.ToLower(fields[1]) == "tambah" {
		// !rutin tambah <kategori> <amount> <frekuensi>
		rawAmt := normalizeAmountText(fields[3])
		amount, err := strconv.ParseFloat(rawAmt, 64)
		if err != nil || amount < minAmount {
			s.ChannelMessageSend(m.ChannelID, "nominal tidak valid")
			return
		}
		freqMap := map[string]string{
			"harian": "daily", "daily": "daily",
			"mingguan": "weekly", "weekly": "weekly",
			"bulanan": "monthly", "monthly": "monthly",
		}
		freq, ok := freqMap[strings.ToLower(fields[4])]
		if !ok {
			s.ChannelMessageSend(m.ChannelID, "frekuensi harus: harian/mingguan/bulanan")
			return
		}
		r, err := recurService.Create(user.ID, fields[2], "expense", amount, "IDR", "", freq, txService)
		if err != nil {
			s.ChannelMessageSend(m.ChannelID, "gagal menyimpan: "+err.Error())
			return
		}
		freqLabel := map[string]string{"daily": "harian", "weekly": "mingguan", "monthly": "bulanan"}
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf(
			"✅ transaksi rutin ditambahkan: **%s** Rp%.0f (%s), pertama jalan %s",
			r.Category.Name, r.Amount, freqLabel[r.Frequency], r.NextRun.Format("02 Jan 2006"),
		))
		return
	}

	if len(fields) >= 3 && strings.ToLower(fields[1]) == "hapus" {
		// !rutin hapus <nomor>
		idx, err := strconv.Atoi(fields[2])
		if err != nil || idx < 1 {
			s.ChannelMessageSend(m.ChannelID, "format: `!rutin hapus <nomor>` (nomor dari list `!rutin`)")
			return
		}
		rs, err := recurService.List(user.ID)
		if err != nil || idx > len(rs) {
			s.ChannelMessageSend(m.ChannelID, "nomor tidak valid, cek `!rutin` untuk daftar")
			return
		}
		target := rs[idx-1]
		if err := recurService.Delete(user.ID, target.ID); err != nil {
			s.ChannelMessageSend(m.ChannelID, "gagal menghapus")
			return
		}
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("🗑️ transaksi rutin **%s** dihapus", target.Category.Name))
		return
	}

	// !rutin → list
	rs, err := recurService.List(user.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "gagal mengambil data")
		return
	}
	if len(rs) == 0 {
		s.ChannelMessageSend(m.ChannelID, "belum ada transaksi rutin. Tambah pakai `!rutin tambah <kategori> <amount> bulanan`")
		return
	}
	freqLabel := map[string]string{"daily": "harian", "weekly": "mingguan", "monthly": "bulanan"}
	var sb strings.Builder
	fmt.Fprintf(&sb, "🔁 **Transaksi Rutin**\n")
	for i, r := range rs {
		fmt.Fprintf(&sb, "\n%d. **%s** — Rp%.0f (%s) | berikutnya: %s",
			i+1, r.Category.Name, r.Amount, freqLabel[r.Frequency], r.NextRun.Format("02 Jan 2006"))
	}
	fmt.Fprintf(&sb, "\n\nHapus pakai `!rutin hapus <nomor>`")
	s.ChannelMessageSend(m.ChannelID, sb.String())
}

// handleTabungan handles:
//   - !tabungan                          → list goals with progress
//   - !tabungan buat <nama> <target>     → create goal
//   - !tabungan tambah <nama> <amount>   → contribute to goal
func handleTabungan(s *discordgo.Session, m *discordgo.MessageCreate, txService *service.TransactionService, savingService *service.SavingService, fields []string) {
	user, err := txService.UserByDiscordID(m.Author.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "akun kamu belum terhubung, ketik `!link emailkamu@example.com` dulu")
		return
	}

	if len(fields) >= 4 && strings.ToLower(fields[1]) == "buat" {
		// !tabungan buat <nama> <target>
		rawAmt := normalizeAmountText(fields[len(fields)-1])
		target, err := strconv.ParseFloat(rawAmt, 64)
		if err != nil || target < minAmount {
			s.ChannelMessageSend(m.ChannelID, "target tidak valid, contoh: `!tabungan buat Motor 15000000`")
			return
		}
		name := strings.Join(fields[2:len(fields)-1], " ")
		goal, err := savingService.Create(user.ID, name, target, "IDR", nil)
		if err != nil {
			s.ChannelMessageSend(m.ChannelID, "gagal membuat goal")
			return
		}
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf(
			"🎯 goal **%s** dibuat! Target: Rp%.0f", goal.Name, goal.TargetAmount,
		))
		return
	}

	if len(fields) >= 4 && strings.ToLower(fields[1]) == "tambah" {
		// !tabungan tambah <nama-prefix> <amount>
		rawAmt := normalizeAmountText(fields[len(fields)-1])
		amount, err := strconv.ParseFloat(rawAmt, 64)
		if err != nil || amount < minAmount {
			s.ChannelMessageSend(m.ChannelID, "nominal tidak valid")
			return
		}
		namePrefix := strings.Join(fields[2:len(fields)-1], " ")
		goal, err := savingService.FindByNamePrefix(user.ID, namePrefix)
		if err != nil {
			s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("goal '%s' tidak ditemukan", namePrefix))
			return
		}
		updated, err := savingService.Contribute(user.ID, goal.ID, amount)
		if err != nil {
			s.ChannelMessageSend(m.ChannelID, "gagal menambahkan tabungan")
			return
		}
		pct := updated.CurrentAmount / updated.TargetAmount * 100
		achievedNote := ""
		if updated.Achieved {
			achievedNote = " 🎉 **Goal tercapai!**"
		}
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf(
			"💰 +Rp%.0f ke **%s** | `%s` %.0f%% (Rp%.0f / Rp%.0f)%s",
			amount, updated.Name, progressBar(pct, 12), pct,
			updated.CurrentAmount, updated.TargetAmount, achievedNote,
		))
		return
	}

	// !tabungan → list all goals
	goals, err := savingService.List(user.ID)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "gagal mengambil data")
		return
	}
	if len(goals) == 0 {
		s.ChannelMessageSend(m.ChannelID, "belum ada goal tabungan. Buat pakai `!tabungan buat <nama> <target>`")
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "🎯 **Tabungan Kamu**\n")
	for _, g := range goals {
		pct := 0.0
		if g.TargetAmount > 0 {
			pct = g.CurrentAmount / g.TargetAmount * 100
		}
		status := ""
		if g.Achieved {
			status = " ✅"
		}
		deadlineNote := ""
		if g.Deadline != nil {
			deadlineNote = fmt.Sprintf(" | deadline: %s", g.Deadline.Format("02 Jan 2006"))
		}
		fmt.Fprintf(&sb, "\n**%s**%s\n`%s` %.0f%% — Rp%.0f / Rp%.0f%s\n",
			g.Name, status,
			progressBar(pct, 12), pct,
			g.CurrentAmount, g.TargetAmount, deadlineNote,
		)
	}
	s.ChannelMessageSend(m.ChannelID, sb.String())
}

// startScheduler runs background jobs:
//   - every hour: process due recurring transactions
//   - every 25th at 08:00 UTC: send monthly summary DMs
func startScheduler(s *discordgo.Session, db *gorm.DB, txService *service.TransactionService, budgetService *service.BudgetService, recurService *service.RecurringService) {
	// Recurring: check every hour
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			created, err := recurService.ProcessDue(txService)
			if err != nil {
				log.Printf("recurring scheduler error: %v", err)
				continue
			}
			for userID, txs := range created {
				var u models.User
				if db.First(&u, "id = ?", userID).Error != nil || u.DiscordID == "" {
					continue
				}
				ch, err := s.UserChannelCreate(u.DiscordID)
				if err != nil {
					continue
				}
				for _, tx := range txs {
					s.ChannelMessageSend(ch.ID, fmt.Sprintf(
						"🔁 transaksi rutin dicatat: pengeluaran Rp%.0f untuk **%s**",
						tx.Amount, tx.Category.Name,
					))
				}
			}
		}
	}()

	// Monthly summary: send on 25th at 08:00 UTC
	go func() {
		for {
			now := time.Now().UTC()
			next := time.Date(now.Year(), now.Month(), 25, 8, 0, 0, 0, time.UTC)
			if !now.Before(next) {
				next = next.AddDate(0, 1, 0)
			}
			time.Sleep(time.Until(next))
			sendMonthlySummaries(s, db, budgetService)
		}
	}()
}

func sendMonthlySummaries(s *discordgo.Session, db *gorm.DB, budgetService *service.BudgetService) {
	// Summarize the current month so far (since summary fires on the 25th)
	month := time.Now().UTC().Format("2006-01")
	t, _ := time.Parse("2006-01", month)

	var users []models.User
	if err := db.Where("discord_id != ''").Find(&users).Error; err != nil {
		log.Printf("monthly summary: failed to fetch users: %v", err)
		return
	}

	for _, u := range users {
		statuses, err := budgetService.ListWithStatus(u.ID, month)
		if err != nil {
			continue
		}

		// build summary from transaction service
		type row struct {
			CategoryName string
			Type         string
			Total        float64
		}
		start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
		end := start.AddDate(0, 1, 0)
		var rows []row
		db.Table("transactions").
			Select("categories.name as category_name, categories.type as type, SUM(transactions.amount) as total").
			Joins("JOIN categories ON categories.id = transactions.category_id").
			Where("transactions.user_id = ? AND transactions.created_at >= ? AND transactions.created_at < ?", u.ID, start, end).
			Group("categories.name, categories.type").
			Scan(&rows)

		var totalIn, totalOut float64
		for _, r := range rows {
			if r.Type == "income" {
				totalIn += r.Total
			} else {
				totalOut += r.Total
			}
		}

		var sb strings.Builder
		fmt.Fprintf(&sb, "📅 **Laporan Bulanan — %s %d**\n", bulanIndo[t.Month()], t.Year())
		fmt.Fprintf(&sb, "\n💚 Pemasukan: **Rp%.0f**\n❤️ Pengeluaran: **Rp%.0f**\n💰 Saldo: **Rp%.0f**\n", totalIn, totalOut, totalIn-totalOut)

		if len(statuses) > 0 {
			fmt.Fprintf(&sb, "\n📊 **Status Budget:**\n")
			for _, st := range statuses {
				icon := "🟢"
				if st.IsOver {
					icon = "🔴"
				} else if st.Percent >= 80 {
					icon = "🟡"
				}
				fmt.Fprintf(&sb, "%s %s: %.0f%% (Rp%.0f / Rp%.0f)\n",
					icon, st.Category.Name, st.Percent, st.Spent, st.Limit)
			}
		}

		ch, err := s.UserChannelCreate(u.DiscordID)
		if err != nil {
			continue
		}
		s.ChannelMessageSend(ch.ID, sb.String())
	}
}

func helpText() string {
	return "**perintah yang tersedia:**\n" +
		"`!link email` - hubungkan akun Discord ke akun app\n" +
		"`!catat beli kopi 25k` - catat transaksi pakai bahasa bebas\n" +
		"`!catat beli figma 15 USD` - otomatis konversi ke IDR\n" +
		"`!out 25000 makan kopi pagi` - catat pengeluaran manual\n" +
		"`!in 500000 gaji` - catat pemasukan manual\n" +
		"`!hapus` - hapus transaksi terakhir\n" +
		"`!budget` - lihat status budget bulan ini\n" +
		"`!budget set makan 500K` - set batas budget kategori\n" +
		"`!rutin` - lihat transaksi rutin\n" +
		"`!rutin tambah gaji 5000000 bulanan` - tambah transaksi rutin\n" +
		"`!rutin hapus <nomor>` - hapus transaksi rutin\n" +
		"`!tabungan` - lihat semua goal tabungan\n" +
		"`!tabungan buat Motor 15000000` - buat goal baru\n" +
		"`!tabungan tambah Motor 500000` - tambah ke tabungan"
}