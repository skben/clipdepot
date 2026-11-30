# Studio di fattibilità: `clipdepot` (Clipboard History CLI + MCP)

**Data:** 2026-11-29  
**Oggetto:** specifica "CLIPHIST v1.0". Il progetto è stato rinominato `clipdepot` (vedi §2.1). La specifica corretta è in [SPEC.md](SPEC.md).  
**Ambiente di sviluppo:** Debian 13 in ChromeOS Crostini (Wayland tramite sommelier, XWayland su `:0`), x86_64.

## 1. Verdetto sintetico
**Fattibile, con riserve.** Il core (storage SQLite+FTS5, CLI Cobra, JSON, server MCP STDIO) ha rischio **basso**: le tecnologie sono mature. Il rischio è tutto nel **monitoraggio della clipboard per piattaforma** e in alcuni requisiti che la specifica dà per scontati ma che le piattaforme non consentono.

| Area | Fattibilità | Rischio |
|---|---|---|
| Storage SQLite + FTS5 | Piena | Basso |
| CLI + output JSON | Piena | Basso |
| Server MCP (STDIO) + Codex/Claude Code | Piena | Basso |
| Linux X11 | Piena (eventi XFixes) | Basso-medio |
| Linux Wayland wlroots/KDE/COSMIC/Hyprland | Piena (protocollo data-control) | Medio |
| **Linux Wayland GNOME** | **Non realizzabile** da client esterno | **Bloccante** |
| macOS | Piena via polling `changeCount` | Medio (privacy pasteboard futura) |
| Windows come *servizio* | **Non realizzabile** (Session 0) | **Bloccante → va riformulato** |
| Windows come processo utente | Piena (`WM_CLIPBOARDUPDATE`) | Basso-medio |
| Privacy "solo locale" con agenti AI | Contraddizione concettuale | Alto (va chiarita) |

## 2. Criticità bloccanti / da correggere nella specifica

1. **Conflitto di nome.** Esiste già `cliphist` di sentriz: clipboard manager per Wayland **scritto in Go**, GPL-3, diffuso (Arch Wiki, pacchetti distro). Stesso nome binario nel PATH, stesso dominio, stesso linguaggio → confusione e collisioni di pacchetto. **Decisione: rinominato in `clipdepot`**, verificato libero il 2026-11-29 (GitHub, Homebrew, AUR, crates.io, npm, PyPI).
2. **GNOME su Wayland.** Mutter non implementa `wlr-data-control` né `ext-data-control-v1`: un client esterno non può leggere la clipboard senza focus. Unica via: un'**estensione GNOME Shell** (JS) che inoltri gli eventi al daemon. La specifica deve dichiarare GNOME Wayland "non supportato" o prevedere l'estensione come componente separato.
3. **Windows service.** I servizi girano in Session 0, isolati dal desktop utente: **non vedono la clipboard dell'utente**. Il daemon Windows deve essere un processo nella sessione utente (avvio con Run key o Task Scheduler "at logon"), con finestra message-only per `AddClipboardFormatListener`.
4. **Ripristino (`copy`) su X11/Wayland.** Il proprietario della selezione deve restare vivo per servirla. Un comando CLI che termina subito "perde" il contenuto. Quindi `clipdepot copy` e `clipboard_copy` devono **delegare al daemon via IPC** (o forkare un processo di servizio come fa `wl-copy`). La specifica non prevede IPC: è un'omissione architetturale.
5. **"Storage esclusivamente locale / nessuna trasmissione cloud" vs MCP.** Tutto ciò che un agente legge via MCP viene inviato al provider LLM (OpenAI, Anthropic). Il tool resta locale, ma i dati escono. Va scritto esplicitamente e mitigato (vedi §5).
6. **Default non sicuro:** `mcp.allow_clipboard_write: true`. Un agente soggetto a prompt injection potrebbe sostituire la clipboard (es. con un comando malevolo che l'utente incolla nel terminale). Default raccomandato: `false`.

## 3. Analisi per piattaforma

### Linux
- **X11:** estensione XFixes `SelectionNotify` → eventi nativi, nessun polling. Realizzabile in Go puro (`github.com/jezek/xgb`). Decidere se monitorare anche la selezione PRIMARY (la specifica non lo dice; consiglio: no di default).
- **Wayland:** `ext-data-control-v1` (successore standard di `wlr-data-control`) su Sway/wlroots, KDE Plasma 6, Hyprland, COSMIC. Due opzioni:
  - **MVP:** affidarsi a `wl-paste --watch` (wl-clipboard) come sottoprocesso. Veloce, dipendenza esterna documentata. È la stessa scelta del cliphist esistente.
  - **Dopo:** client Wayland nativo in Go (binding meno maturi → rischio medio).
- **Rilevamento:** `XDG_SESSION_TYPE`, `WAYLAND_DISPLAY`, presenza del global data-control, fallback a X11/XWayland (che però su Wayland vede solo le app XWayland).
- **Source application:** su Wayland **non è ottenibile** (nessuna API). Su X11 solo in modo euristico (finestra attiva). `source_application` sarà spesso NULL e l'esclusione per app non può funzionare su Wayland.
- **Hint password manager:** `x-kde-passwordManagerHint=secret` (KeePassXC, KDE). Nessuno standard su GNOME.
- **Ambiente attuale (Crostini?):** la clipboard passa per sommelier/ChromeOS; il supporto data-control va **verificato con uno spike**. Se manca, lo sviluppo e i test di piattaforma Linux vanno fatti su un'altra macchina/VM.

### macOS
- Nessuna notifica di cambio: l'unica via è il **polling di `NSPasteboard.changeCount`** (economico, 250–500 ms va bene; la richiesta "evitare polling" non è applicabile qui).
- Richiede Cocoa → **CGO** oppure `purego`/`ebitengine` per chiamare Objective-C senza CGO; alternativa minima: `pbpaste` (solo testo, nessun changeCount → sconsigliato).
- **Pasteboard privacy:** macOS 26 ha introdotto `accessBehavior` e alert per lettura programmatica senza interazione; oggi è opt-in, ma Apple ha annunciato l'intenzione di renderlo default. Rischio medio: un daemon in background potrebbe richiedere un permesso esplicito dell'utente.
- Hint password manager: tipi `org.nspasteboard.ConcealedType` / `TransientType` / `AutoGeneratedType` (convenzione nspasteboard.org, usata da 1Password, Bitwarden…).
- Source app: `NSWorkspace.frontmostApplication` (euristico). LaunchAgent: fattibile. Firma/notarizzazione necessarie per la distribuzione (costo Apple Developer).

### Windows
- `AddClipboardFormatListener` + `WM_CLIPBOARDUPDATE`: eventi nativi, realizzabile in Go puro con `golang.org/x/sys/windows`.
- `GetClipboardOwner` → PID → nome processo: source app affidabile.
- Hint: formati `ExcludeClipboardContentFromMonitorProcessing`, `CanIncludeInClipboardHistory=0`, `CanUploadToCloudClipboard=0`.
- Lock della clipboard: `OpenClipboard` può fallire se un'altra app la tiene aperta → retry con backoff (la specifica lo prevede genericamente).
- IPC: named pipe al posto del socket Unix.

## 4. Stack tecnologico — valutazione

| Scelta della specifica | Valutazione | Raccomandazione |
|---|---|---|
| Go, Cobra, slog, YAML, Go testing, GoReleaser | Adeguati e maturi | Confermare (`gopkg.in/yaml.v3` o `goccy/go-yaml`) |
| SQLite | Adeguato | Driver Go puro per evitare CGO. **Esito della Fase 0:** `modernc.org/sqlite` va in OOM in compilazione su una VM da 2,7 GB; adottato **`github.com/ncruces/go-sqlite3`** (+ `ext/fts5`). `mattn/go-sqlite3` richiede CGO. |
| FTS5 | Adeguato | Tabella FTS5 *external content* su `clips.content_text` con trigger, per non duplicare il testo |
| MCP | Adeguato | **SDK ufficiale `github.com/modelcontextprotocol/go-sdk`** (stabile dalla v1.0, ultima v1.7.0 con spec 2026-07-28), trasporto STDIO |
| Libreria clipboard generica | — | Evitare `golang.design/x/clipboard` (no Wayland, CGO su macOS) e `atotto/clipboard` (solo shell-out, no monitor). Provider propri per piattaforma. |

**Impatto CGO:** solo il provider macOS lo richiederebbe (salvo `purego`). Build macOS su runner macOS in CI (GitHub Actions); Linux e Windows cross-compilati da Linux senza CGO.

## 5. Privacy e sicurezza — valutazione
- Permessi: directory 0700, DB 0600; su Windows ACL del profilo utente.
- **Cancellazione definitiva:** `DELETE` non basta. Serve `PRAGMA secure_delete=ON`, pulizia delle tabelle ombra FTS5 e checkpoint del WAL/`VACUUM` periodico. Altrimenti i dati "cancellati" restano nel file.
- **Cifratura a riposo:** non richiesta dalla specifica; il DB in chiaro è un rischio. Da valutare in Fase 3 (SQLCipher richiede CGO; `ncruces` offre un VFS cifrato (adiantum) da valutare). Consiglio: documentare il limite e affidarsi alla cifratura del disco.
- **Rilevamento segreti:** regex (chiavi AWS, token GitHub/JWT, chiavi private PEM, carte di credito con Luhn) + entropia. Utile ma, come dice la specifica, non sufficiente. Gli hint dei password manager (§3) vanno controllati **prima** di leggere il contenuto.
- **Esposizione agli agenti (rischio principale):**
  - Prompt injection: il contenuto della clipboard è input non fidato. Gli output MCP devono marcarlo come dato e non come istruzione.
  - Esfiltrazione verso i provider LLM: default con risultati brevi/troncati, esclusione dei sensibili, opzione `mcp.max_age` / `mcp.allowed_types`, log di audit degli accessi MCP (senza contenuti).
  - Scrittura: `allow_clipboard_write: false` di default. Gli harness chiedono già conferma per i tool, ma non va dato per scontato.
- Logging senza contenuti: fattibile; serve un test che lo verifichi.

## 6. Ambiguità della specifica da risolvere
1. `is_sensitive` vs `store_sensitive: false`: se i sensibili non si salvano, la colonna serve solo con `store_sensitive: true`. Va definito il comportamento.
2. `content` (BLOB) e `content_text` duplicano il testo: definire quando `content_text` è valorizzato (solo testo UTF-8 valido?) e usare FTS external content.
3. Accesso al DB: CLI e MCP leggono **direttamente** SQLite (WAL, `busy_timeout`) o passano dal daemon? Raccomandazione: letture dirette in sola lettura, scritture (copy, delete, clear) via daemon quando è attivo; il daemon è l'unico writer della cattura.
4. `--exclude-app`, `--exclude-pattern`, `--max-items`, `--retention-days`, `--disable-monitoring`: su quale comando? (`start`? `config set`?)
5. Formato di `--since`: durata (`2h`), data ISO, o entrambi?
6. Versionamento dello schema JSON: busta `{ "schema_version": 1, "data": … }` oppure campo per oggetto?
7. Comportamento di `clear` rispetto ai preferiti; `favorite` come toggle o set/unset?
8. Retention: si applica anche ai preferiti?
9. Dimensione massima per elemento (immagini, testi enormi): non specificata; serve un limite (es. 1–5 MB) per non far esplodere DB e risposte MCP.
10. Criterio 10–11 ("Codex/Claude Code interrogano la cronologia"): la verifica end-to-end richiede account e CLI reali e non è automatizzabile in CI. Serve una procedura manuale documentata, con test automatici solo a livello di protocollo MCP (client SDK in-process).
11. "Non dichiarare supportata una piattaforma non verificata": con l'ambiente attuale si verifica solo Linux. macOS e Windows richiedono hardware/VM o runner CI. Per X11/Wayland basta una sessione headless (Xvfb, `sway --headless`) per test semi-automatici.

## 7. Integrazione agenti — fattibilità
- **Claude Code:** `claude mcp add --scope user clipdepot -- clipdepot mcp` (scope user/project), verifica con `claude mcp list` e `/mcp`.
- **Codex:** `~/.codex/config.toml` → `[mcp_servers.clipdepot] command = "clipdepot" args = ["mcp"]` (o `codex mcp add`). Da riverificare sulla versione corrente al momento dell'implementazione.
- Il server MCP non dipende dal daemon per le letture: funziona anche col monitoraggio spento. Nessuna logica specifica per i client nel core: fattibile così come richiesto.

## 8. Stima dell'impegno (1 sviluppatore senior, giorni/persona indicativi)

| Fase | Contenuto | Stima |
|---|---|---|
| 0 — Spike | data-control in questo ambiente, SQLite puro Go + FTS5, SDK MCP, IPC | 2–3 |
| 1 — MVP Linux | storage, CLI, JSON, daemon, provider Wayland (wl-paste) + X11, mock, test | 8–12 |
| 2 — MCP | server, 6 tool, config Codex/Claude, test protocollo, verifica manuale | 3–5 |
| 3 — Robustezza | privacy, retention, secure delete, servizi utente, macOS + Windows provider | 12–18 |
| 4 — Estensioni | immagini/HTML, import/export, TUI | 8–15 |
| **Totale** | | **~33–53** |

I tempi per macOS/Windows assumono accesso a macchine reali; senza, restano "sperimentali".

## 9. Matrice dei rischi principali

| Rischio | Prob. | Impatto | Mitigazione |
|---|---|---|---|
| GNOME Wayland non monitorabile | Certa | Alto | Dichiarare non supportato / estensione Shell in Fase 4 |
| Ambiente Crostini senza data-control | Media | Alto (blocca lo sviluppo locale) | Spike giorno 1; VM con Sway/KDE |
| macOS rende default l'alert pasteboard | Media | Medio | Usare l'API `detect` prima della lettura; documentare il permesso |
| Prompt injection / esfiltrazione via MCP | Media | Alto | Default restrittivi, write off, esclusione sensibili, audit |
| Collisione nome con sentriz/cliphist | Certa | Medio | Rinominare prima del primo rilascio |
| Dati residui dopo delete | Alta se ignorato | Alto | secure_delete + FTS + VACUUM, test dedicato |
| Lock/contesa SQLite | Bassa | Medio | WAL, busy_timeout, writer unico |

## 10. Raccomandazioni operative
1. ~~Rinominare il progetto~~: fatto, `clipdepot`.
2. ~~Correggere la specifica~~: fatto, vedi [SPEC.md](SPEC.md) v1.1.
3. Eseguire la **Fase 0 di spike** prima della Fase 1:
   - installare Go (≥1.24);
   - verificare `wl-paste --watch` / data-control nell'ambiente attuale;
   - prototipo SQLite puro Go con FTS5 (esito: `ncruces/go-sqlite3`);
   - "hello" MCP STDIO con go-sdk registrato in Claude Code.
4. Approccio "Linux first", provider mock per tutti i test, macOS/Windows dietro build tag ed etichettati "sperimentali" fino a verifica reale.
5. Introdurre fin dalla Fase 1 l'interfaccia IPC daemon (socket Unix / named pipe), necessaria per `copy`.

## Verifica dello studio
Le affermazioni critiche vanno riconfermate con gli spike di Fase 0:
- `wl-paste --watch echo` reagisce a una copia? (data-control disponibile)
- FTS5 funziona con il driver puro Go (verificato con `ncruces/go-sqlite3`)
- `claude mcp list` mostra il server di prova "connected"

## Fonti
- https://github.com/modelcontextprotocol/go-sdk/releases
- https://wayland.app/protocols/ext-data-control-v1
- https://gitlab.gnome.org/GNOME/mutter/-/issues/524
- https://mjtsai.com/blog/2025/05/12/pasteboard-privacy-preview-in-macos-15-4
- https://developer.apple.com/forums/thread/794560
- https://github.com/sentriz/cliphist

## Esito della Fase 0 (2026-11-29)
- Go 1.27.4 installato in `~/.local/go`.
- `wl-clipboard` assente. Su Crostini la clipboard è comunque accessibile via **XWayland `:0`** con XFixes: la lettura, gli eventi e il ripristino sono verificati.
- `modernc.org/sqlite` va in OOM in compilazione (VM da 2,7 GB). Adottato `ncruces/go-sqlite3`: FTS5 ok, e il test "nessun residuo dopo delete" passa.
- SDK MCP ufficiale v1.8.0: il server stdio risponde a `initialize`, `tools/list` e `tools/call`.
