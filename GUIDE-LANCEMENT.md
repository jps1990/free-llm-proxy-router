# Lancer et mettre à jour Free LLM Router

Ce guide regroupe tout ce qu'il faut pour mettre le proxy en route sur cette machine,
puis l'utiliser depuis Cursor. Aucune clé API n'est écrite ici.

## 1. Prérequis

| Outil | Pourquoi | Vérifier |
|---|---|---|
| Go 1.23 ou plus récent (le projet compile avec 1.24) | compile le proxy | `go version` |
| Node.js | fait tourner pnpm | `node -v` |
| pnpm | lance les scripts `up` et `dev` | `pnpm -v` |
| Git 2.38 ou plus récent | vérifie et intègre les mises à jour | `git --version` |
| Make | lance la compilation Go | `make --version` |

## 2. Commandes du quotidien

Toutes les commandes se lancent à la racine du dépôt.

```bash
pnpm run up  # récupère les mises à jour, lance les tests, recompile et met à jour cloudflared
pnpm dev     # compile et démarre le proxy (127.0.0.1:8080 par défaut)
pnpm start   # compile et démarre le routeur de production dans Docker
pnpm audit:start   # 2e routeur Ollama-only sur 127.0.0.1:8090 (audit sécu local)
pnpm audit:scan    # enchaîne les modèles sécu Ollama sur ce dépôt (voir docs/AUDIT-LOCAL.md)
```

- Utilise `pnpm run up` pour mettre à jour le dépôt. La commande intégrée `pnpm up` met à jour les dépendances Node.
- `pnpm run up` récupère tous les dépôts distants et leurs tags. Il intègre la branche amont
  configurée pour la branche courante. Si Git détecte un conflit, la commande s'arrête avant
  la fusion. Ensuite, elle installe les dépendances du verrou pnpm, lance les tests Go et
  recompile les trois binaires (proxy, scan et bench).
- `pnpm dev` recompile le proxy depuis les sources à chaque lancement. Utilise Ctrl+C pour
  l'arrêter. Passe `pnpm dev --port 8081` pour changer de port.

### Production avec Docker

Lance `pnpm start` avec ton compte Linux ayant accès à Docker. La commande construit l’image depuis
le code de ce checkout et démarre un conteneur en arrière-plan. Le conteneur utilise les clés
fournisseurs de tes fichiers `.env` habituels et écoute sur `127.0.0.1:8080`.
Si le port est occupé, lance `pnpm start --port 8081`. Pour arrêter le conteneur, utilise `pnpm stop`.

Le panneau **Clés API privées** permet de créer une clé par client, de remplacer une clé et
de la révoquer pendant que le routeur roule. Copie chaque nouvelle clé tout de suite. Le
routeur enregistre son empreinte SHA‑256 dans le volume Docker en mode `0600`.
Utilise la clé comme jeton Bearer ou dans l’en-tête Azure `api-key`.

```bash
pnpm production keys create cursor
pnpm production keys list
pnpm production keys rotate cursor
pnpm production keys revoke cursor
```

`rotate` remplace la valeur immédiatement. Pour une transition sans coupure, crée une deuxième
clé, teste-la dans ton client, puis révoque l’ancienne. Avec une image Docker antérieure,
fais `pnpm stop` puis `pnpm start` une fois pour activer la gestion des clés. La clé initiale
`default` garde sa valeur et reste accessible avec `pnpm production key` jusqu’à son remplacement
ou sa révocation. Son fichier d’origine reste protégé en `0600`.

Pour servir le routeur même quand ton PC est éteint, lance-le sur une machine Linux qui reste en
ligne et fais pointer son proxy HTTPS vers le port Docker. Sur un service qui exécute directement
le binaire, comme Fly.io, crée les clés sur un volume persistant avec
`free-llm-proxy keys --file /data/access-keys.json create cursor`, puis lance
`free-llm-proxy --host 0.0.0.0 --port 8080 --auth-keys /data/access-keys.json --require-auth`.
Avec `--auth-keys`, seules les clés actives de ce registre donnent accès à l’API.

Le panneau **Production** permet de démarrer ou d’arrêter Docker et de copier la clé privée.
Pour démarrer depuis l’interface sur un autre serveur, configure un contexte Docker SSH avec
`docker context create mon-serveur --docker host=ssh://utilisateur@serveur`. Dans **Serveur de
déploiement**, choisis ce contexte et indique l’adresse HTTPS de ton proxy inverse. Le serveur
doit utiliser la même architecture Linux que le poste qui construit l’image. La commande
équivalente est `pnpm start --context mon-serveur --url https://routeur.example.com`.
Chaque contexte possède son propre registre. Ajoute `--context mon-serveur` aux commandes
`pnpm production keys` pour gérer les clés de ce serveur.

Dans **Routeur distant HTTPS**, tu peux aussi vérifier l’adresse et la clé d’un service existant,
comme une application Fly.io.

### Application de bureau Tauri

Le tableau de bord permet de gérer les clés API, de choisir une stratégie et un port, et de
démarrer ou d'arrêter le proxy. L'interface suit la langue du système et propose un bouton EN / FR.

En plus des prérequis du proxy, il faut Rust 1.90 ou plus récent (via [rustup](https://rustup.rs))
et les [dépendances système de Tauri](https://v2.tauri.app/start/prerequisites/). Lance ces commandes
depuis la racine du dépôt.

```bash
pnpm install --frozen-lockfile
pnpm desktop:dev
pnpm desktop:build  # génère le paquet Debian
```

Les commandes `make desktop-dev` et `make desktop-build` restent disponibles. Le paquet Debian
inclut le binaire Go et le catalogue du checkout. L'application enregistre ses clés dans
`~/.free-llm-proxy-router/.env` (permissions `0600`).

## 3. Adresse à mettre dans Cursor

| Réglage | Valeur |
|---|---|
| Base URL (OpenAI-compatible) | `http://localhost:8080/v1` |
| Clé API | n'importe quelle valeur (ex. `unused`), ou ton `proxy.auth_token` s'il est défini |
| Nom du modèle | `auto` (ou une stratégie, ou un modèle gratuit listé par `GET /v1/models`) |

Dans Cursor : **Settings → Models → Override OpenAI Base URL**, colle l'adresse, puis ajoute
le modèle `auto`.

Pour le parcours Azure OpenAI de la branche Cursor, consulte la [section Cursor du README](README.md#cursor).
Ce parcours utilise le déploiement `jpcode` et une adresse HTTPS accessible à Cursor.

Pour `ia.chatprout.com`, lance `pnpm tunnel`. La commande démarre le proxy Cursor sur
`127.0.0.1:18787` et connecte le tunnel Cloudflare `cursor-llm` avec la route DNS existante.
Utilise `Ctrl+C` pour l’arrêter. Dans le tableau de bord, **Tunnel Cursor**
présente déjà l’adresse, le déploiement et le port. Tu peux y démarrer ou arrêter
le même tunnel et ouvrir la gestion de ses clés. Dans Cursor, conserve l’adresse de base
`https://ia.chatprout.com` et le déploiement Azure OpenAI `jpcode`.

Le premier lancement importe la clé Cursor existante sous le nom `default`.
Gère ensuite les clés du tunnel avec `pnpm tunnel:keys list`,
`pnpm tunnel:keys create laptop`, `pnpm tunnel:keys rotate laptop` et
`pnpm tunnel:keys revoke laptop`.

Chaque clé, y compris une ancienne clé, dispose par défaut de 30 requêtes par minute
glissante. Ajuste le plafond d'une clé avec `pnpm tunnel:keys limit laptop 10`.
La commande `list` affiche les plafonds. Le routeur Docker prend aussi en charge
`pnpm production keys limit laptop 10`. La limite s'applique à toutes les requêtes
authentifiées du même processus. Une requête au-delà du plafond reçoit un HTTP 429,
avec le délai avant le prochain essai dans `Retry-After`. Le compteur repart au
redémarrage du proxy.

Après une rotation, remplace la clé dans le client dès que la commande affiche la
nouvelle valeur. L'ancienne est immédiatement refusée. Les journaux d'accès
identifient la clé par son nom, sans sa valeur ou son empreinte.

**Attention avec l'image Docker publiée.** Son option `--allow-no-auth` autorise
un lancement sans jeton. Pour un usage local, publie uniquement
`-p 127.0.0.1:8080:8080`. Pour un accès réseau, configure un jeton ou le registre
de clés et utilise `--require-auth` pour exiger l'authentification au démarrage.
Le parcours `pnpm start` utilise déjà cette protection.

**Avant tout tunnel, définis un token.** Le proxy consomme tes quotas : sans token, n'importe
qui connaissant l'URL du tunnel peut l'utiliser. Mets dans `.env` :

```bash
PROXY_AUTH_TOKEN=une-longue-chaine-aleatoire
```

Puis mets ce même token dans Cursor à la place de `unused`, comme clé API. Ne laisse jamais le
proxy sans token sur une adresse accessible depuis l'extérieur.

## 4. Vérifier que le proxy répond

Dans un second terminal :

```bash
curl -s http://127.0.0.1:8080/v1/models | head -c 300; echo
```

Une réponse JSON listant `auto` et des modèles signifie que tout est prêt.

Test d'une requête complète :

```bash
curl -s http://127.0.0.1:8080/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"auto","messages":[{"role":"user","content":"dis bonjour en un mot"}]}'
```

## 5. Configuration

Le proxy lit sa configuration dans cet ordre :

1. le fichier passé avec `-c chemin/vers/config.yaml`
2. `./config.yaml`
3. `~/.config/free-llm-proxy-router/config.yaml`
4. à défaut, `configs/config.example.yaml` (embarqué)

Créer ta propre config :

```bash
bash scripts/setup.sh    # écrit un config de départ dans ~/.config/free-llm-proxy-router/
```

Clés API : elles se mettent dans un fichier `.env` à la racine (ignoré par git), par exemple
`GROQ_API_KEY=...` et `OPENROUTER_API_KEY=...`. Les noms exacts sont dans
`configs/config.example.yaml`. Sans clé, le provider est ignoré au démarrage. Au démarrage,
le proxy affiche la liste des providers actifs et de ceux qui sont ignorés.

Réglages utiles dans la config :

- `proxy.host` : `127.0.0.1` par défaut. Ne mets `0.0.0.0` que si tu définis aussi
  `proxy.auth_token` (ou `PROXY_AUTH_TOKEN`). Sans token, le proxy refuse de démarrer sur une
  adresse non locale.
- `proxy.port` : `8080` par défaut.
- `proxy.auth_token` : si défini, les clients doivent l'envoyer comme clé API. Préfère la
  variable d'environnement `PROXY_AUTH_TOKEN` (dans `.env`) pour ne pas l'écrire dans un
  fichier.

## 6. Catalogue des modèles gratuits

Le proxy charge `configs/catalog.json`. S'il a plus de 24 h, il affiche un avertissement. Pour
le mettre à jour :

```bash
./bin/free-llm-scan update
```

## 7. Problèmes fréquents

| Symptôme | Cause probable | Solution |
|---|---|---|
| `./bin/free-llm-proxy: No such file or directory` | le binaire n'est pas compilé | `pnpm run up` (ou `make build-proxy`) |
| `pnpm up` ne fait pas de git pull | `up` est une commande intégrée de pnpm | utiliser `pnpm run up` |
| `pnpm run up` indique qu'il manque une branche amont | la branche ne suit aucune branche distante | `git branch --set-upstream-to=<remote>/<branche>` |
| `pnpm run up` signale un conflit | des changements locaux et distants touchent les mêmes fichiers | consulter `git status` et les chemins signalés par Git |
| `address already in use` sur 8080 | un autre proxy tourne déjà | Ctrl-C dans l'autre terminal, ou change `proxy.port` |
| `providers ready:` ne liste rien d'utile | pas de clé API | ajoute au moins une clé dans `.env` |
| Cursor ne se connecte pas | `localhost` non joignable depuis Cursor | voir section 3 (tunnel HTTPS) |
| `go: ... proxy.golang.org ... not allowed` | pas d'accès réseau au module proxy | relance avec accès à `proxy.golang.org` ou un cache Go local |
| Erreur `read-only file system` sur le cache Go | cache Go en lecture seule | `GOCACHE=$TMPDIR/go-build make build-proxy` |

## 8. Fichiers importants

- `package.json` : scripts `up` et `dev`
- `configs/config.example.yaml` : configuration de référence
- `configs/catalog.json` : catalogue des modèles gratuits
- `bin/` : binaires compilés (ignoré par git)
- `.env` : clés API (ignoré par git, ne jamais le committer)
