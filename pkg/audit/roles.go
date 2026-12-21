package audit

// Role is one step in the sequential security audit pipeline.
// Agent matches proxy.agents in configs/config.audit-local.yaml when targeting
// the local audit router, or may be overridden per run.
type Role struct {
	ID                 string `json:"id"`
	Agent              string `json:"agent"`
	Model              string `json:"model"`
	Title              string `json:"title"`
	Order              int    `json:"order"`
	Mode               string `json:"mode"` // manifest | batched_code | synthesis
	ContextBudgetChars int    `json:"context_budget_chars"`
	MaxOutputTokens    int    `json:"max_output_tokens"`
	Heavy              bool   `json:"heavy"`
	SystemBrief        string `json:"-"`
	SkillPath          string `json:"skill_path,omitempty"`
}

// Pipeline is the built-in fallback when no skills/ directory is found on disk.
// When skills/audit-*/SKILL.md files exist, LoadSkills takes precedence.
var Pipeline = []Role{
	{
		ID:                 "triage",
		Agent:              "audit-triage",
		Model:              "IHA089/drana-infinity-3b:3b",
		Title:              "Inventaire et priorisation Expo/WebApp",
		Order:              1,
		Mode:               "manifest",
		ContextBudgetChars: 36000,
		MaxOutputTokens:    2048,
		SystemBrief: `Mode TRIAGE DÉFENSIF uniquement sur un dépôt autorisé.
À partir de la liste de chemins et des contrôles passifs fournis, cartographie les frontières de confiance (Expo Router, API, auth, stockage, Supabase/RLS, configs) et classe les 15 à 25 chemins les plus critiques avec une ligne "pourquoi" par entrée.
Réponds en français. Masque tout secret avec [REDACTED]. Pas d'exploit ni de code offensif.`,
	},
	{
		ID:                 "sast",
		Agent:              "audit-sast",
		Model:              "h4cker/hacker-ai:latest",
		Title:              "Revue statique (SAST / OWASP / Expo)",
		Order:              2,
		Mode:               "batched_code",
		ContextBudgetChars: 14000,
		MaxOutputTokens:    2048,
		SystemBrief: `Revue de code statique défensive (SAST / OWASP Top 10 / MASVS / Expo).
Ne signale un finding que si un chemin concret Input -> Sink est visible dans le code.
Format par finding: titre, sévérité (Critique/Haute/Moyenne/Basse), fichier:ligne, preuve dans le code, correctif concret.
Réponds en français. Masque tout secret avec [REDACTED]. Pas d'exploitation pas à pas.`,
	},
	{
		ID:                 "crypto",
		Agent:              "audit-crypto",
		Model:              "C4YP70N1C/neo:latest",
		Title:              "Secrets, crypto, stockage & Supabase RLS",
		Order:              3,
		Mode:               "batched_code",
		ContextBudgetChars: 36000,
		MaxOutputTokens:    4096,
		SystemBrief: `Focus secrets (EXPO_PUBLIC_*, SUPABASE_SERVICE_ROLE_KEY), chiffrement, stockage (SecureStore vs AsyncStorage), JWT/sessions, politiques RLS Supabase, CORS/TLS, configs fail-open.
Ne recopie JAMAIS de secret brut (masque avec [REDACTED]).
Réponds en français avec findings structurés (sévérité, fichier:ligne, preuve, correctif).`,
	},
	{
		ID:                 "redteam",
		Agent:              "audit-redteam",
		Model:              "xploiter/pentester:v2",
		Title:              "Modélisation de menaces & contrôle d'accès (défensif)",
		Order:              4,
		Mode:               "synthesis",
		ContextBudgetChars: 14000,
		MaxOutputTokens:    2048,
		SystemBrief: `Modélisation de menaces défensive (OWASP API Top 10 / STRIDE) en lab local autorisé.
À partir des constats accumulés, décris 3 à 5 scénarios défensifs (BOLA/IDOR, contrôle d'accès, confiance client/serveur, rate-limiting) avec prérequis, vérifications défensives et détection. Zéro payload weaponisé.`,
	},
	{
		ID:                 "deep",
		Agent:              "audit-deep",
		Model:              "CyberCrew/notmythos-8b:3.8-27b-uncensored",
		Title:              "Relecture profonde & tri faux positifs (lourd)",
		Order:              5,
		Mode:               "synthesis",
		ContextBudgetChars: 14000,
		MaxOutputTokens:    2048,
		Heavy:              true,
		SystemBrief: `Relecture transverse défensive: élimine les faux positifs sans preuve Input -> Sink, croise avec les contrôles passifs (npm audit, tsc, headers), identifie les angles manqués de logique métier et race conditions.
Réponds en français, concis, masque tout secret avec [REDACTED].`,
	},
	{
		ID:                 "report",
		Agent:              "audit-report",
		Model:              "IHA089/drana-infinity-7b:7b",
		Title:              "Rapport final & plan de remédiation",
		Order:              6,
		Mode:               "synthesis",
		ContextBudgetChars: 48000,
		MaxOutputTokens:    6144,
		SystemBrief: `Rédige le rapport d'audit défensif final en markdown: résumé exécutif, synthèse des contrôles passifs, tableau des findings dédupliqués par sévérité, plan de remédiation priorisé (P0–P2) et plan de tests défensifs (Jest/Vitest/Expo/RLS/headers). Masque tout secret avec [REDACTED].`,
	},
}
