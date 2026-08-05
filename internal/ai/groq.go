package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const groqEndpoint = "https://api.groq.com/openai/v1/chat/completions"

type Client struct {
	APIKey string
	Model  string
	HTTP   *http.Client
}

func NewClient(apiKey, model string) *Client {
	if model == "" {
		model = "llama-3.1-8b-instant"
	}
	return &Client{
		APIKey: apiKey,
		Model:  model,
		HTTP:   &http.Client{Timeout: 15 * time.Second},
	}
}

// ParsedTransaction is the structured result the model is asked to return.
// "Valid" plus "Reason" is the guard rail: the model is instructed to reject
// anything that isn't clearly a transaction instead of guessing.
type ParsedTransaction struct {
	Valid    bool    `json:"valid"`
	Reason   string  `json:"reason"`
	Type     string  `json:"type"`
	Amount   float64 `json:"amount"`   // in original currency
	Currency string  `json:"currency"` // ISO 4217 code, default "IDR"
	Category string  `json:"category"`
	Note     string  `json:"note"`
}

type chatRequest struct {
	Model          string            `json:"model"`
	Messages       []chatMessage     `json:"messages"`
	ResponseFormat responseFormatObj `json:"response_format"`
	Temperature    float64           `json:"temperature"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormatObj struct {
	Type string `json:"type"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// ParseTransaction sends a free-form Indonesian message (e.g. "beli kopi 25k")
// to Groq's free-tier LLM API and asks it to extract a structured transaction.
// existingCategories gives the model context so it reuses categories the user
// already has instead of creating near-duplicates.
func (c *Client) ParseTransaction(ctx context.Context, message string, existingCategories []string) (*ParsedTransaction, error) {
	if c.APIKey == "" {
		return nil, errors.New("GROQ_API_KEY is not set")
	}

	categoryList := "belum ada kategori"
	if len(existingCategories) > 0 {
		categoryList = strings.Join(existingCategories, ", ")
	}

	systemPrompt := fmt.Sprintf(`Kamu adalah parser transaksi keuangan pribadi berbahasa Indonesia.
Balas HANYA dengan JSON valid, tanpa teks lain, dengan struktur persis:
{"valid": bool, "reason": string, "type": "income" atau "expense", "amount": number, "currency": string, "category": string, "note": string}

Aturan:
- "valid" = false kalau pesan bukan pencatatan transaksi keuangan, atau nominal/kategorinya nggak jelas sama sekali. Isi "reason" dengan alasan singkat dalam bahasa Indonesia.
- "amount" adalah angka dalam mata uang aslinya. Konversi singkatan: "25k"/"25rb"/"25 ribu" jadi 25000, "5jt"/"5 juta" jadi 5000000.
- "amount" harus lebih dari 0. Kalau nggak masuk akal, set valid=false.
- "currency" adalah kode ISO 4217 mata uang (contoh: "IDR", "USD", "EUR", "SGD"). Default "IDR". Deteksi dari konteks: "$15" → USD, "€20" → EUR, "15 dolar" → USD.
- "category" adalah jenis/tipe dari transaksi, bukan nama itemnya. Kelompokkan ke jenis yang logis: kopi/teh/jus → "minuman", nasi/mie/ayam → "makan", ojek/bensin/parkir → "transport", netflix/game/bioskop → "hiburan", listrik/air/internet → "tagihan", gaji/bonus/freelance → "pendapatan". Maksimal dua kata, huruf kecil.
- Kalau ada kategori yang cocok maknanya di daftar berikut, PAKAI itu persis. Daftar kategori yang sudah ada: [%s]
- "note" opsional, ringkas detail tambahan dari pesan aslinya (misal lokasi, keterangan extra).
- "type" adalah "expense" untuk pengeluaran, "income" untuk pemasukan. Default "expense" kalau ambigu tapi jelas ini transaksi.`, categoryList)

	reqBody := chatRequest{
		Model: c.Model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: message},
		},
		ResponseFormat: responseFormatObj{Type: "json_object"},
		Temperature:    0,
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, groqEndpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var chatResp chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return nil, err
	}
	if chatResp.Error != nil {
		return nil, fmt.Errorf("groq api error: %s", chatResp.Error.Message)
	}
	if len(chatResp.Choices) == 0 {
		return nil, errors.New("empty response from groq")
	}

	var parsed ParsedTransaction
	if err := json.Unmarshal([]byte(chatResp.Choices[0].Message.Content), &parsed); err != nil {
		return nil, fmt.Errorf("failed to parse model output: %w", err)
	}

	return &parsed, nil
}
