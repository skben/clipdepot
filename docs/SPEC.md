# CLIPDEPOT
## Documento di analisi e specifiche tecniche
**Versione:** 1.1 (2026-11-29)
**Destinatario:** agente di sviluppo (Codex, Claude Code) o sviluppatore
**Tipo:** Software Requirements & Technical Design Specification
**Riferimento:** [studio-di-fattibilita.md](studio-di-fattibilita.md)

---

## Changelog v1.0 → v1.1

| # | Modifica | Motivo |
|---|---|---|
| 1 | Nome `cliphist` → **`clipdepot`** | `cliphist` è già un clipboard manager Go per Wayland molto diffuso (sentriz, GPL-3) |
| 2 | Matrice di supporto esplicita; GNOME Wayland non supportato | Mutter non implementa data-control |
| 3 | Su Windows niente servizio: si usa un processo nella sessione utente | Session 0 isolation |
| 4 | Nuovo modulo IPC daemon; `copy` delegato al daemon | Su X11/Wayland il proprietario della selezione deve restare vivo |
| 5 | `mcp.allow_clipboard_write: false` di default | Difesa da prompt injection |
| 6 | Dati esposti via MCP dichiarati come "in uscita verso il provider LLM" | Correzione della premessa "nessuna trasmissione cloud" |
| 7 | SQLite Go puro `github.com/ncruces/go-sqlite3` (+ `ext/fts5`) e SDK MCP ufficiale | Niente CGO, cross-compile semplice; `modernc.org/sqlite` scartato perché la sua compilazione va in OOM su macchine con meno di 3 GB di RAM (verificato nella Fase 0) |
| 8 | Hint dei password manager per piattaforma, controllati prima della lettura | Rilevamento più affidabile |
| 9 | Schema: `last_seen_at`, `source_hint`, FTS5 external content, `schema_migrations` | Deduplicazione e consistenza |
| 10 | Busta JSON `schema_version`, exit code numerati, `--since` definito | Erano ambiguità |
| 11 | Cancellazione definitiva (secure_delete, FTS, WAL, VACUUM) | `DELETE` lascia residui nel file |
| 12 | Limite per elemento `max_item_bytes`, anteprime MCP troncate | Dimensioni del DB e delle risposte |
| 13 | NFR misurabili, Fase 0 di spike, procedura manuale per gli harness | Criteri verificabili |

---

# 1. Obiettivo del progetto

Realizzare `clipdepot`, uno strumento CLI multipiattaforma per la gestione della cronologia degli appunti.

Il sistema deve consentire di:
- monitorare automaticamente la clipboard del sistema operativo;
- memorizzare localmente i contenuti copiati;
- consultare e ricercare la cronologia;
- ripristinare contenuti precedenti nella clipboard;
- esporre le funzionalità tramite CLI;
- rendere la cronologia accessibile agli agenti AI tramite Model Context Protocol (MCP), con Codex e Claude Code come client di riferimento.

**Principio architetturale:** il monitoraggio della clipboard (daemon) è separato dall'accesso ai dati (archivio SQLite condiviso). Agenti e CLI interrogano l'archivio e non leggono la clipboard del sistema operativo.

**Confine della privacy:** `clipdepot` non trasmette nulla in rete. Però **ciò che un agente legge via MCP viene inviato al provider LLM dell'harness** (OpenAI, Anthropic, …). Questo va dichiarato nella documentazione utente, e l'esposizione MCP ha default restrittivi (§5, §8).

# 2. Requisiti generali

## 2.1 Piattaforme e matrice di supporto

| Piattaforma | Meccanismo | Stato v1 |
|---|---|---|
| Linux X11 | XFixes `SelectionNotify` (Go puro, `jezek/xgb`) | Supportata |
| Linux Wayland con `ext-data-control-v1` / `wlr-data-control` (Sway/wlroots, KDE Plasma 6, Hyprland, COSMIC) | MVP: sottoprocesso `wl-paste --watch`; poi client nativo | Supportata |
| Linux Wayland GNOME (Mutter) | Nessun protocollo disponibile | **Non supportata**; in Fase 4 un'estensione GNOME Shell opzionale |
| ChromeOS Crostini | Clipboard sincronizzata da sommelier su XWayland → provider X11 | Supportata dopo verifica |
| macOS | Polling `NSPasteboard.changeCount` | Sperimentale finché non è verificata su hardware |
| Windows | `AddClipboardFormatListener` / `WM_CLIPBOARDUPDATE` | Sperimentale finché non è verificata su hardware |

L'architettura usa interfacce astratte per isolare le differenze tra sistemi operativi. Una piattaforma si dichiara "supportata" solo dopo una verifica reale documentata.

## 2.2 Stack tecnologico

| Componente | Tecnologia |
|---|---|
| Linguaggio | Go ≥ 1.24 |
| CLI | `github.com/spf13/cobra` |
| Database | SQLite via `github.com/ncruces/go-sqlite3` (Go puro, wasm2go; FTS5 tramite `ext/fts5`) |
| Full-text search | SQLite FTS5 (external content) |
| Protocollo agenti | MCP, SDK ufficiale `github.com/modelcontextprotocol/go-sdk` v1.x, trasporto STDIO |
| Configurazione | YAML (`gopkg.in/yaml.v3`) |
| Logging | `log/slog` |
| X11 | `github.com/jezek/xgb` |
| Win32 / syscall | `golang.org/x/sys` |
| Test | `testing` della libreria standard |
| Build | GoReleaser |

CGO è ammesso **solo** nel provider macOS (in alternativa `purego`). Linux e Windows si compilano con `CGO_ENABLED=0`.

# 3. Architettura

```
            ┌──────────── daemon (processo utente) ─────────────┐
 OS clip ──►│ ClipboardProvider → Privacy filter → Storage (W)  │
            │            ▲                                       │
            │            └── IPC server (copy/delete/clear/...)  │
            └──────────────────────┬─────────────────────────────┘
                                   │ socket Unix / named pipe
   CLI ── letture dirette (RO) ──► SQLite (WAL) ◄── letture dirette (RO) ── MCP server (stdio)
   CLI ── scritture ─────────► IPC ◄──────────── scritture ──────────────── MCP server
```

## 3.1 Clipboard Monitor

Responsabilità:
- rilevare nuove copie;
- leggere gli hint dei password manager **prima** del contenuto;
- acquisire il contenuto e identificarne il formato;
- calcolare l'hash SHA-256;
- evitare duplicati consecutivi;
- passare il contenuto al filtro privacy e poi allo storage;
- gestire la clipboard non disponibile con retry e backoff esponenziale (massimo 5 s).

Interfaccia:

```go
type Capabilities struct {
    Events        bool // notifiche native (false = polling)
    SourceApp     bool // source_application affidabile
    Write         bool
    Primary       bool
    Formats       []string
}

type Event struct {
    Formats []string  // MIME / UTI / formati Win32 offerti
    Hints   []string  // hint dei password manager rilevati
    Source  string    // app sorgente, se nota
    At      time.Time
}

type Item struct {
    MIME string
    Data []byte
}

type ClipboardProvider interface {
    Name() string
    Capabilities() Capabilities
    Watch(ctx context.Context) (<-chan Event, error)
    Read(ctx context.Context, preferred []string) (Item, error)
    Write(ctx context.Context, item Item) error // il chiamante deve restare vivo (daemon)
    Close() error
}
```

Implementazioni: `x11`, `wayland`, `darwin`, `windows`, `mock`. Selezione automatica:
1. `CLIPDEPOT_PROVIDER` o `monitor.provider` (forzato);
2. Wayland con data-control;
3. X11 (`DISPLAY`);
4. errore "piattaforma non supportata" (exit code 5).

Quando il provider X11 lavora su una sessione Wayland, viene registrato un avviso: vede solo le app XWayland, salvo ambienti che sincronizzano la clipboard (Crostini).

Regole:
- Si monitora solo la selezione CLIPBOARD; `monitor.include_primary: false`.
- Hint dei password manager (qualsiasi hint presente → elemento ignorato, senza leggerne il contenuto):
  - macOS: `org.nspasteboard.ConcealedType`, `org.nspasteboard.TransientType`, `org.nspasteboard.AutoGeneratedType`;
  - Linux: target/MIME `x-kde-passwordManagerHint` (valore `secret`);
  - Windows: `ExcludeClipboardContentFromMonitorProcessing`, `CanIncludeInClipboardHistory` = 0.
- `source_application`:
  - affidabile su Windows (`GetClipboardOwner` → processo);
  - euristico su macOS (frontmost app) e su X11 (`_NET_ACTIVE_WINDOW` / `WM_CLASS`);
  - **sempre NULL su Wayland**: l'esclusione per app lì non è possibile e va documentato.
- Elementi oltre `storage.max_item_bytes` (default 2 MiB) vengono scartati e registrati nel log con la sola dimensione.
- Un elemento vuoto o fatto solo di spazi viene ignorato.

## 3.2 Daemon

Responsabilità:
- avvio e arresto;
- monitoraggio;
- configurazione;
- unico writer delle catture;
- server IPC;
- retention periodica;
- logging;
- recupero dopo interruzioni (WAL di SQLite).

- **Istanza singola:** lock file `$XDG_RUNTIME_DIR/clipdepot/daemon.lock` (flock). Su Windows mutex con nome.
- **IPC:**
  - socket Unix `$XDG_RUNTIME_DIR/clipdepot/clipdepot.sock` (directory 0700, socket 0600; fallback `~/.cache/clipdepot/`);
  - named pipe `\\.\pipe\clipdepot-<user>` su Windows;
  - protocollo JSON lines `{"id":1,"method":"copy","params":{"id":42}}` → `{"id":1,"result":…}` / `{"id":1,"error":{…}}`.
  - Metodi: `status`, `copy`, `delete`, `clear`, `favorite`, `pause`, `resume`, `shutdown`.
- **Proprietà della clipboard:** `copy` scrive tramite il provider del daemon, che resta proprietario della selezione (X11) o la serve tramite `wl-copy` (Wayland MVP).
- **Avvio come servizio:**
  - Linux: unit systemd `--user` (`WantedBy=graphical-session.target`), generata da `clipdepot service install`;
  - macOS: LaunchAgent `~/Library/LaunchAgents/…clipdepot.plist`;
  - Windows: **niente Windows Service** (Session 0 non vede la clipboard dell'utente); attività di Task Scheduler "at logon" nella sessione utente.
- **Modalità foreground:** `clipdepot start --foreground`, con log su stderr.
- `clipdepot start` senza `--foreground` avvia il processo staccato (`setsid`) e attende che risponda su IPC (timeout 5 s).

## 3.3 Storage

Percorso del database:
- Linux: `$XDG_DATA_HOME/clipdepot/clipdepot.db` (default `~/.local/share/clipdepot/`);
- macOS: `~/Library/Application Support/clipdepot/`;
- Windows: `%LOCALAPPDATA%\clipdepot\`.

Pragma: `journal_mode=WAL`, `busy_timeout=5000`, `secure_delete=ON`, `foreign_keys=ON`. Directory 0700, file 0600.

### Tabella `clips`

| Colonna | Tipo | Note |
|---|---|---|
| id | INTEGER PRIMARY KEY | |
| content | BLOB NOT NULL | byte originali |
| content_text | TEXT NULL | solo se il contenuto è UTF-8 valido |
| content_type | TEXT NOT NULL | `text`, `code`, `url`, `image`, `html`, `binary` |
| mime | TEXT NOT NULL | MIME di origine |
| content_hash | TEXT NOT NULL | SHA-256 esadecimale |
| source_application | TEXT NULL | |
| source_hint | TEXT NULL | hint rilevato (se `store_sensitive`) |
| created_at | TEXT NOT NULL | RFC 3339 in UTC |
| last_seen_at | TEXT NOT NULL | aggiornato quando si ricopia lo stesso contenuto |
| size_bytes | INTEGER NOT NULL | |
| is_favorite | INTEGER NOT NULL DEFAULT 0 | |
| is_sensitive | INTEGER NOT NULL DEFAULT 0 | |

Indici: `created_at`, `content_hash`, `content_type`.
FTS: `clips_fts` è FTS5 `content='clips', content_rowid='id'` su `content_text` (tokenizer `unicode61 remove_diacritics 2`), con trigger insert/update/delete.
Migrazioni: tabella `schema_migrations(version, applied_at)` e file SQL incorporati con `embed`.

Semantica:
- **Deduplicazione:** se l'hash è uguale a quello dell'ultimo elemento, si aggiorna `last_seen_at` e non si crea una riga. Con `monitor.deduplicate: global`, un duplicato non consecutivo sposta l'elemento esistente in cima (aggiorna `last_seen_at` e l'ordine) invece di duplicarlo.
- **Ordinamento:** per `last_seen_at DESC, id DESC`.
- **`is_sensitive`:**
  - vale 1 solo se `privacy.store_sensitive: true` e il detector o un hint segnalano il contenuto;
  - con `store_sensitive: false`, il contenuto sensibile **non viene salvato**.
- **Classificazione:**
  - `url`: una sola riga che passa `url.Parse` con schema http/https/ftp/file;
  - `code`: euristica (indentazione, parole chiave, simboli `{};=>`);
  - altrimenti `text`.
- Ricerca: parole, frasi tra virgolette, prefissi `term*`, ordinamento per data o per rank, `limit`/`offset`. Gli elementi sensibili sono esclusi salvo `--include-sensitive` (solo da CLI).
- Ogni operazione di scrittura avviene in una transazione.

# 4. Funzionalità CLI

Eseguibile: `clipdepot`. Flag globali:
- `--config <path>`;
- `--db <path>`;
- `--json` (equivale a `--format json`);
- `--log-level`.

Accesso ai dati:
- lettura (`list`, `get`, `latest`, `search`, `stats`): diretta sul DB in sola lettura;
- scrittura (`copy`, `delete`, `clear`, `favorite`, `pause`, `resume`): via IPC se il daemon è attivo; altrimenti diretta su DB, tranne `copy`.
- `copy` senza daemon:
  - su X11/Wayland fallisce con exit code 4;
  - su macOS/Windows scrive direttamente.

| Comando | Descrizione | Opzioni |
|---|---|---|
| `start` | Avvia il daemon | `--foreground`, `--exclude-app`, `--exclude-pattern`, `--max-items`, `--retention-days`, `--disable-monitoring` (sovrascrivono la configurazione per quella esecuzione) |
| `stop` | Arresta il daemon | |
| `status` | Stato: running, PID, provider, capability, in pausa o no, numero di elementi | `--json` |
| `pause` / `resume` | Sospende o riprende la cattura | |
| `list` | Cronologia | `--limit` (20), `--offset`, `--type`, `--since`, `--favorites`, `--include-sensitive`, `--json` |
| `get <id>` | Un elemento | `--format text\|json`, `--raw` (byte originali su stdout) |
| `latest` | Ultimo elemento | `--format text\|json`, `--raw` |
| `search <query>` | Ricerca FTS | `--limit`, `--offset`, `--since`, `--type`, `--include-sensitive`, `--json` |
| `copy <id>` | Ripristina nella clipboard | |
| `delete <id>...` | Elimina definitivamente | |
| `favorite <id>` | Segna come preferito | `--remove` |
| `clear` | Svuota la cronologia | `--force`, `--include-favorites` (di default i preferiti restano) |
| `stats` | Numero di elementi, byte, tipi, primo/ultimo elemento | `--json` |
| `config path\|show\|init\|set <k> <v>\|validate` | Configurazione | |
| `service install\|uninstall` | Avvio automatico | |
| `mcp` | Server MCP su stdio | |
| `version` | Versione, commit, schema JSON | `--json` |

- `--since` accetta una durata (`30m`, `2h`, `7d`) o un timestamp RFC 3339 / data `YYYY-MM-DD`.
- In formato testo, `list` stampa `id`, data locale, tipo e anteprima su una riga (max 80 caratteri, newline resi come `⏎`).
- `clear` senza `--force` chiede conferma su TTY. Se stdin non è un TTY e manca `--force`, fallisce con exit 2.

Exit code:

| Codice | Significato |
|---|---|
| 0 | ok |
| 1 | errore generico |
| 2 | uso errato |
| 3 | elemento non trovato |
| 4 | daemon non attivo |
| 5 | piattaforma o provider non supportati |
| 6 | configurazione non valida |

# 5. Integrazione con agenti AI

## 5.1 Server MCP

`clipdepot mcp` usa l'SDK ufficiale Go e il trasporto STDIO. Legge il DB direttamente e funziona anche col daemon spento. Usa IPC solo per `clipboard_copy`.

| Tool | Parametri | Annotazioni | Output |
|---|---|---|---|
| `clipboard_list` | `limit` (≤ `search.max_results`), `offset`, `content_type`, `since` | readOnly | elenco con `preview` troncata a `mcp.preview_chars` |
| `clipboard_search` | `query` (obbl.), `limit`, `since`, `content_type` | readOnly | come list |
| `clipboard_get` | `id` (obbl.) | readOnly | contenuto completo (solo testo; per i binari solo metadati) |
| `clipboard_latest` | – | readOnly | contenuto completo |
| `clipboard_stats` | – | readOnly | statistiche |
| `clipboard_copy` | `id` (obbl.) | destructive | registrato **solo** se `mcp.allow_clipboard_write: true` |

Regole:
- **I sensibili non vengono mai esposti via MCP**, senza override da parte dell'agente.
- `mcp.max_age` (es. `7d`, vuoto = illimitato) e `mcp.allowed_types` limitano ciò che l'agente vede.
- Il contenuto della clipboard è dato non fidato. Ogni risultato include `"untrusted_content": true` e la descrizione dei tool lo dichiara.
- Output come `structuredContent` (stessa busta JSON del §6) più un blocco testo equivalente.
- Audit log in `…/clipdepot/mcp-audit.log` (JSON lines: timestamp, tool, id/conteggio). **Mai il contenuto.**
- Nessuna logica specifica per un client nel core.

## 5.2 Codex

Configurazione in `~/.codex/config.toml`, oppure `codex mcp add clipdepot -- clipdepot mcp`:

```toml
[mcp_servers.clipdepot]
command = "clipdepot"
args = ["mcp"]
```

Da verificare sulla versione corrente di Codex all'implementazione e documentare in `docs/agents.md`.

## 5.3 Claude Code

```sh
claude mcp add --scope user clipdepot -- clipdepot mcp
claude mcp list        # deve mostrare clipdepot: ✓ Connected
```

Esempio di progetto in `.mcp.json`: `{"mcpServers":{"clipdepot":{"command":"clipdepot","args":["mcp"]}}}`.

## 5.4 Compatibilità futura
Nessuna dipendenza da un client specifico. Un trasporto HTTP streamable resta possibile in futuro, ma solo su `127.0.0.1` e con un token.

# 6. Output JSON

Stdout, una sola riga o pretty con `--pretty`:

```json
{
  "schema_version": 1,
  "data": {
    "id": 42,
    "content": "SELECT * FROM users",
    "encoding": "utf-8",
    "content_type": "code",
    "mime": "text/plain",
    "created_at": "2026-11-28T20:30:00Z",
    "last_seen_at": "2026-11-28T20:30:00Z",
    "size_bytes": 19,
    "is_favorite": false,
    "is_sensitive": false,
    "source_application": null
  }
}
```

- Le liste hanno `data.items` e `data.total`.
- Contenuti binari: `"encoding": "base64"`.
- Errori su stderr: `{"schema_version":1,"error":{"code":"not_found","message":"clip 42 not found"}}`. In modalità testo l'errore è una riga leggibile.
- Codici di errore stabili: `not_found`, `invalid_argument`, `daemon_not_running`, `unsupported_platform`, `invalid_config`, `internal`.
- Timestamp RFC 3339 in UTC. Nessun messaggio decorativo in modalità JSON. Compatibile con jq.
- `schema_version` cambia solo per modifiche incompatibili; i campi nuovi sono additivi.

# 7. Gestione dei contenuti

Priorità MVP: testo semplice, codice, URL, testo multilinea (MIME `text/plain;charset=utf-8`, `UTF8_STRING`, `text/plain`).

Fase 4: immagini (`image/png`), HTML, rich text, binari. I binari restano BLOB e non vengono mai convertiti in stringa; JSON e MCP li espongono in base64 o con i soli metadati.

# 8. Privacy e sicurezza

- Storage solo locale; il processo non apre connessioni di rete.
- Permessi:
  - directory 0700;
  - DB, log e socket 0600;
  - su Windows l'ACL del profilo utente.
- Esclusioni:
  - `privacy.exclude_apps` (dove `source_application` è disponibile);
  - `privacy.exclude_patterns` (regex Go applicate al testo);
  - hint dei password manager (§3.1), sempre attivi.
- Detector di segreti (`privacy.detect_sensitive: true`). Rileva:
  - chiavi AWS (`AKIA…`/`ASIA…`);
  - chiavi GCP (`AIza…`);
  - token GitHub (`gh[pousr]_…`, `github_pat_…`);
  - token Slack (`xox[baprs]-…`);
  - chiavi Anthropic/OpenAI (`sk-ant-…`, `sk-…`);
  - JWT;
  - blocchi PEM `PRIVATE KEY`;
  - carte di credito (13–19 cifre con controllo di Luhn);
  - stringhe senza spazi di lunghezza ≥ 20 con entropia di Shannon > 4,0 bit/char.

  Il rilevamento automatico **non basta** a garantire la sicurezza, e la documentazione lo dichiara.
- Contenuti sensibili: con `store_sensitive: false` (default) non vengono salvati. Se vengono salvati, sono esclusi da ricerca, list e MCP salvo `--include-sensitive` da CLI.
- Retention:
  - `storage.max_items` e `storage.retention_days`, applicati all'avvio e ogni ora;
  - i preferiti sono esclusi da entrambi.
- Cancellazione definitiva: `secure_delete=ON`, trigger FTS (delete), `INSERT INTO clips_fts(clips_fts) VALUES('optimize')` e `wal_checkpoint(TRUNCATE)`, più `VACUUM` dopo `clear`.
- Monitoraggio disattivabile: `monitor.enabled: false`, `--disable-monitoring`, `pause`.
- Logging: **mai contenuti**, solo id, dimensioni, tipi e hash troncato. Un test lo verifica.
- Cifratura a riposo: non presente nella v1 (limite documentato); si raccomanda la cifratura del disco.

# 9. Configurazione

File:
- Linux: `$XDG_CONFIG_HOME/clipdepot/config.yaml`;
- macOS: `~/Library/Application Support/clipdepot/config.yaml`;
- Windows: `%APPDATA%\clipdepot\config.yaml`.

Se il file manca si usano i default. `clipdepot config init` scrive il file commentato.

```yaml
storage:
  path: ""                # vuoto = percorso di piattaforma
  max_items: 10000
  retention_days: 30      # 0 = illimitato
  max_item_bytes: 2097152

monitor:
  enabled: true
  provider: auto          # auto | x11 | wayland | darwin | windows
  polling_interval_ms: 500  # solo per i provider a polling (macOS)
  deduplicate: consecutive  # off | consecutive | global
  include_primary: false

privacy:
  exclude_apps: []
  exclude_patterns: []
  detect_sensitive: true
  store_sensitive: false

search:
  enabled: true
  max_results: 100

mcp:
  enabled: true
  allow_clipboard_write: false
  preview_chars: 200
  max_age: ""             # es. "7d"; vuoto = illimitato
  allowed_types: []       # vuoto = tutti i tipi non sensibili
  audit_log: true

log:
  level: info
```

Validazione all'avvio:
- chiavi sconosciute → errore;
- intervalli: `polling_interval_ms` ≥ 100, `max_items` ≥ 1, `preview_chars` 20–10000;
- regex compilabili.

Gli errori indicano chiave e valore, con exit code 6.

# 10. Struttura del progetto

```text
clipdepot/
├── cmd/clipdepot/main.go
├── internal/
│   ├── cli/            # comandi cobra, formattazione output
│   ├── app/            # servizi di dominio (cattura, query, retention)
│   ├── clipboard/      # provider.go, mock/, x11/, wayland/, darwin/, windows/
│   ├── daemon/         # ciclo di vita, lock
│   ├── ipc/            # protocollo, client, server
│   ├── storage/        # sqlite, migrazioni (embed), ricerca FTS
│   ├── privacy/        # detector, filtri, hint
│   ├── config/
│   ├── mcpserver/
│   ├── paths/          # percorsi per piattaforma
│   └── output/         # busta JSON, errori, exit code
├── configs/            # config.example.yaml, unit systemd, plist
├── docs/               # SPEC.md, studio-di-fattibilita.md, agents.md, platforms.md
├── scripts/
├── go.mod
├── Makefile
├── .goreleaser.yaml
└── README.md
```

Il dominio (`app`) dipende solo da interfacce (`ClipboardProvider`, `Store`); le infrastrutture le implementano.

# 11. Requisiti non funzionali

| Requisito | Obiettivo |
|---|---|
| Avvio CLI (`list`) | < 50 ms con 10k elementi |
| Ricerca FTS | < 50 ms con 10k elementi |
| RSS daemon in idle | < 30 MB |
| CPU daemon in idle | < 0,5% (provider a eventi) |
| Durabilità | nessuna perdita dopo il commit (WAL, `synchronous=NORMAL`) |
| Concorrenza | daemon come writer, N lettori; nessun `SQLITE_BUSY` visibile all'utente |

Si preferiscono gli eventi nativi; il polling solo dove non esistono (macOS).

# 12. Testing

- **Unit:** deduplicazione, hash, classificazione, storage, FTS, configurazione, privacy (detector, pattern, hint), busta JSON, parsing di `--since`, exit code.
- **Integrazione:**
  - CLI↔DB su DB temporaneo;
  - daemon + provider mock + storage;
  - IPC (copy/delete/clear);
  - MCP con un client in-process dell'SDK (`InMemoryTransport`);
  - retention;
  - cancellazione: dopo `delete` la stringa non è più presente nei byte del file DB.
- **Test di non-leak:** un contenuto noto copiato non compare nei log né nell'audit MCP.
- **Piattaforma (semi-automatici, build tag `platform`):**
  - X11 con Xvfb;
  - Wayland con `sway --headless` + `wl-clipboard`;
  - macOS e Windows su runner CI dedicati.
- Nessun test automatico dipende dalla clipboard reale: si usa il provider mock.

# 13. Roadmap

- **Fase 0 — Spike:** toolchain, provider disponibili nell'ambiente, `ncruces/go-sqlite3` + FTS5, "hello" MCP registrato in Claude Code.
- **Fase 1 — MVP Linux:** struttura, storage + FTS, provider X11 e Wayland (wl-paste) e mock, daemon + IPC, comandi principali con JSON, deduplicazione, test.
- **Fase 2 — AI:** server MCP, 6 tool, `docs/agents.md` con procedura di verifica per Codex e Claude Code.
- **Fase 3 — Robustezza:** privacy completa, retention, `service install`, gestione errori, provider macOS e Windows, GoReleaser.
- **Fase 4 — Estensioni:** immagini, HTML, import/export, client Wayland nativo, estensione GNOME Shell, TUI.

# 14. Criteri di accettazione (MVP = Fasi 1–2)

1. `go build ./...` e `go vet ./...` passano con `CGO_ENABLED=0` su Linux.
2. Il daemon cattura le copie su almeno una piattaforma della matrice, verificata e documentata in `docs/platforms.md`.
3. I contenuti testuali vengono salvati in SQLite e sopravvivono al riavvio.
4. list, search, get e latest funzionano, anche in JSON (busta v1).
5. `copy <id>` ripristina l'elemento e un'altra app lo incolla.
6. Il server MCP espone i tool previsti; `clipboard_copy` solo se abilitato.
7. Claude Code e Codex interrogano la cronologia secondo la procedura in `docs/agents.md` (verifica manuale documentata con data e versione dell'harness).
8. `go test ./...` passa.
9. Default di privacy rispettati: sensibili non salvati, mai esposti via MCP, nessun contenuto nei log.

# 15. Istruzioni operative per l'agente di sviluppo

- Procedere per fasi, iniziando dalla Fase 0; mantenere il progetto compilabile a ogni passo.
- Scrivere i test insieme alle funzionalità. Non simulare funzionalità non implementate; nessuno stub nei componenti dichiarati completati.
- Dipendenze minime, mature, con licenza compatibile (MIT/BSD/Apache).
- Non dichiarare supportata una piattaforma non verificata; documentare i limiti in `docs/platforms.md`.
- Al termine di ogni fase: test, build, report di funzionalità e limiti, aggiornamento della documentazione.
