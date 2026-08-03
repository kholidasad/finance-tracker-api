package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const maxInputLength = 500

var (
	// HTML tags dan XSS patterns
	htmlXSSPattern = regexp.MustCompile(
		`(?i)<\s*(script|img|iframe|a|svg|object|embed|form|input|link|meta|style|body|html)[\s/>]` +
			`|javascript\s*:` +
			`|data\s*:\s*text/html` +
			`|on\w+\s*=` +
			`|&#\d+;` +
			`|&\w+;`,
	)

	// SQL injection patterns
	sqlPattern = regexp.MustCompile(
		`(?i)\b(union\s+select|drop\s+table|drop\s+database|insert\s+into|delete\s+from|` +
			`update\s+\w+\s+set|exec\s*\(|execute\s*\(|xp_\w+|sp_\w+|` +
			`cast\s*\(|convert\s*\(|declare\s+@|waitfor\s+delay|` +
			`information_schema|sys\.tables|sysobjects)\b` +
			`|--\s` +
			`|/\*.*\*/` +
			`|'\s*(or|and)\s+['"\d]` +
			`|;\s*(drop|delete|update|insert|exec)`,
	)

	// AI prompt injection patterns
	promptInjectionPattern = regexp.MustCompile(
		`(?i)(ignore\s+(previous|above|all|prior)\s+(instructions?|prompt|context)` +
			`|disregard\s+(previous|above|all|prior)` +
			`|forget\s+(your\s+)?(previous\s+)?(instructions?|rules?|guidelines?)` +
			`|you\s+are\s+now\s+` +
			`|act\s+as\s+(a\s+|an\s+)?` +
			`|pretend\s+(to\s+be|you\s+are|you're)` +
			`|roleplay\s+as` +
			`|new\s+(system\s+)?instructions?:` +
			`|system\s*:\s*` +
			`|<\|im_start\|>` +
			`|<\|system\|>` +
			`|\[INST\]` +
			`|\[SYSTEM\]` +
			`|jailbreak` +
			`|abaikan\s+instruksi` +
			`|lupakan\s+instruksi` +
			`|instruksi\s+baru` +
			`|sekarang\s+kamu\s+adalah)`,
	)

	// Kata kasar Indonesia & Inggris
	profanityList = []string{
		// Indonesia
		"anjing", "bangsat", "babi", "kontol", "memek", "ngentot", "jancok",
		"cuk", "asu", "bajingan", "keparat", "sialan", "goblok", "tolol",
		"brengsek", "kampret", "taik", "pepek", "puki", "monyet", "bedebah",
		"setan", "iblis", "laknat", "kurang ajar", "bego",
		// Inggris
		"fuck", "shit", "bitch", "bastard", "cunt", "dick", "pussy",
		"asshole", "motherfucker", "whore", "nigger", "faggot",
	}
)

type violation int

const (
	violationNone violation = iota
	violationTooLong
	violationXSS
	violationSQL
	violationPromptInjection
	violationProfanity
)

// checkInput validates the message content for security issues.
// Returns a user-facing rejection message, or empty string if safe.
func checkInput(content string) string {
	if utf8.RuneCountInString(content) > maxInputLength {
		return "pesan terlalu panjang (maks 500 karakter)"
	}

	if htmlXSSPattern.MatchString(content) {
		return "pesan ditolak: mengandung konten yang tidak diizinkan"
	}

	if sqlPattern.MatchString(content) {
		return "pesan ditolak: mengandung konten yang tidak diizinkan"
	}

	if promptInjectionPattern.MatchString(content) {
		return "pesan ditolak: mengandung konten yang tidak diizinkan"
	}

	lower := strings.ToLower(content)
	for _, kata := range profanityList {
		if strings.Contains(lower, kata) {
			return "pesan ditolak: gunakan bahasa yang sopan"
		}
	}

	return ""
}
