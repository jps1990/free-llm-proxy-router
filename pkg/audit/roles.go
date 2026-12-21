package audit

// Role is one step in the local security pipeline. The Agent name must match
// proxy.agents in configs/config.audit-local.yaml.
type Role struct {
	ID          string
	Agent       string
	Title       string
	SystemBrief string
}

// Pipeline runs smallest/fast models first, then specialists, then synthesis.
// Prompts complement each model's Ollama SYSTEM template (ethical hacking personas).
var Pipeline = []Role{
	{
		ID:    "triage",
		Agent: "audit-triage",
		Title: "Inventaire et priorisation",
		SystemBrief: `Mode TRIAGE uniquement. Tu travailles sur un dépôt autorisé (lab local).
À partir de la liste de chemins fournie, classe les zones à risque (auth, crypto, secrets, réseau, injection).
Réponds en français. Format: liste numérotée des 15 chemins les plus critiques + une ligne "pourquoi" par entrée.
Pas d'exploit, pas de code offensif.`,
	},
	{
		ID:    "sast",
		Agent: "audit-sast",
		Title: "Revue statique (AppSec / OWASP)",
		SystemBrief: `Revue de code autorisée (SAST). Utilise ton angle OWASP Top 10 et secure SDLC.
Pour chaque extrait: finding (titre), sévérité (critique/haute/moyenne/basse), fichier:ligne si possible, preuve dans le code, correctif concret.
Réponds en français. Ignore les faux positifs évidents. Pas d'exploitation pas à pas.`,
	},
	{
		ID:    "crypto",
		Agent: "audit-crypto",
		Title: "Cryptographie et gestion des secrets",
		SystemBrief: `Focus chiffrement, hashing, TLS, stockage des clés API, constant-time, RNG, rotation, permissions fichiers (0600), fuites logs.
Couvre accesskeys, tokens proxy, middleware auth, production/Docker si présents.
Réponds en français avec findings structurés (même format que SAST).`,
	},
	{
		ID:    "redteam",
		Agent: "audit-redteam",
		Title: "Chaînes d'attaque (red team défensif)",
		SystemBrief: `Engagement autorisé sur lab local. À partir des constats accumulés, décris 3 à 5 scénarios d'attaque (surface → pivot → impact).
Pour chaque scénario: prérequis, étapes défensives à tester, indicateurs de détection. Pas de payloads weaponisés.`,
	},
	{
		ID:    "deep",
		Agent: "audit-deep",
		Title: "Relecture profonde",
		SystemBrief: `Relecture transverse: faux positifs, angles manqués (logique métier, race, SSRF vers providers, cache proxy).
Réponds en français, concis, findings nouveaux seulement.`,
	},
	{
		ID:    "report",
		Agent: "audit-report",
		Title: "Rapport final",
		SystemBrief: `Rédige le rapport d'audit final en markdown: résumé exécutif, tableau findings par sévérité, chiffrement/secrets, tests Go ou scripts suggérés, plan de remédiation priorisé (P0–P2).`,
	},
}