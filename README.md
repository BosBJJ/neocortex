# NeoCortex

A local web app for students to write notes, store the slide decks they receive (PDF and PowerPoint),
organise both by course and tag, and search across everything, including the text inside each slide.
Each student runs their own copy; all data is encrypted on disk with a key that only their password can unlock.

![NeoCortex Dashboard](docs/screenshots/dashboard.png)

## Screenshots

### Document Viewer
View PDFs alongside automatically extracted text and page-specific notes.

![Document Viewer](docs/screenshots/doc-viewer.png)

### Full-Text Search
Search across notes and documents with highlighted matches.

![Search](docs/screenshots/search.png)

### Vocabulary Extraction
Automatically discover terms and definitions from uploaded documents.

![Vocabulary](docs/screenshots/vocab.png)

### Flashcards
Study extracted vocabulary using spaced repetition.

| Question | Answer |
|---|---|
| ![Question](docs/screenshots/flashcard-1.png) | ![Answer](docs/screenshots/flashcard-2.png) |

## Getting started (step by step)

You don't need to know how to program. You'll type a few commands into a **terminal**: a window where you type
instructions instead of clicking. Copy each command exactly, press **Enter**, and wait for it to finish.

Neocortex runs on your own computer. Nothing is uploaded anywhere, and it works without internet once it's set up.

### Step 1: Install Go (one time only)

Go is the programming language Neocortex is written in. You need it once, to build the app.

1. Go to <https://go.dev/dl/> and download the installer at the top of the page for your computer:
   - **Windows:** the file ending in `windows-amd64.msi` (or `windows-arm64.msi` on an ARM laptop such as a Surface Pro X / Snapdragon PC).
   - **Mac:** the file ending in `darwin-arm64.pkg` for Apple chips (M1, M2, M3, M4…), or `darwin-amd64.pkg` for older Intel Macs.
     Not sure? Apple menu  → **About This Mac**: "Chip: Apple M…" means arm64, "Processor: Intel" means amd64.
   - **Linux:** the file ending in `linux-amd64.tar.gz` (or `linux-arm64.tar.gz` on ARM, e.g. a Raspberry Pi).
2. Install it:
   - **Windows / Mac:** double-click the downloaded file and click through the installer (the defaults are fine).
   - **Linux:** open a terminal and run these two commands (change the file name if yours is different):

     ```bash
     sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf ~/Downloads/go1.27.3.linux-amd64.tar.gz
     ```

     ```bash
     echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.profile
     ```

     Then log out and back in (or restart).
3. **Check it worked.** Open a **new** terminal window (see step 2 for how) and type:

   ```bash
   go version
   ```

   You should see something like `go version go1.27.3 …`. The number must be **1.27.3 or higher**.
   If it says the command isn't found, see [If something goes wrong](#if-something-goes-wrong).

### Step 2: Open a terminal in the Neocortex folder

The Neocortex folder is the one that contains this README, `run.sh` and `main.go`.

- **Windows 11:** open the folder in File Explorer, right-click an empty spot inside it and choose **Open in Terminal**.
  (Windows 10: hold **Shift**, right-click an empty spot and choose **Open PowerShell window here**.)
- **Mac:** open the **Terminal** app (press Cmd+Space, type `Terminal`, press Enter). Type `cd` followed by a space,
  then drag the Neocortex folder from Finder into the Terminal window and press **Enter**.
- **Linux:** right-click an empty spot in the folder and choose **Open in Terminal**, or use `cd` as on a Mac.

**Check you're in the right place:** type `ls` (Mac/Linux) or `dir` (Windows) and press Enter.
You should see `README.md`, `run.sh` and `main.go` in the list.

### Step 3: Start Neocortex

**Mac / Linux**, type:

```bash
./run.sh
```

**Windows**, type these two commands, one at a time:

```powershell
go build -o bin\note-keeper.exe .
```

```powershell
.\bin\note-keeper.exe
```

The **first** start takes a minute or two: it downloads a few things and builds the app (this part needs internet).
It's ready when you see a line ending like this (with today's date and time in front):

```
Neocortex running at http://127.0.0.1:8080  (data: data)
```

If an error appears right after it, look it up in [If something goes wrong](#if-something-goes-wrong).

**Leave this terminal window open** while you use Neocortex. Closing it stops the app.

### Step 4: Open it in your browser

Go to **<http://127.0.0.1:8080>** in any browser (Chrome, Firefox, Edge, Safari). Bookmark it.

The first time, click **Create account**. You'll then see your **recovery key**: save it somewhere safe (print it,
write it down or keep it in a password manager). It's the only way back in if you forget your password.

### Step 5: Stop it when you're done

Click on the terminal window and press **Ctrl+C** (on a Mac too: Ctrl, not Cmd). Closing the terminal window also stops it.

Everything is already saved; stopping the app never loses notes. Closing the browser tab does **not** stop the app.

### Next time

Skip step 1. Just do **steps 2, 3 and 4**: open a terminal in the folder, start it, open <http://127.0.0.1:8080>.

### Where your notes are kept

Everything you save is encrypted in the **`data`** folder inside the Neocortex folder.

- **Don't delete or move the `data` folder.** It *is* your notes.
- To keep a copy somewhere else (a USB stick, cloud drive), use **Download backup** in the account menu (top right).
- To move to a new computer, set up Neocortex there and use **Restore backup** on the login screen.
- When you get a newer version of Neocortex, replace the other files but **keep your `data` folder**, then start it
  as usual. (On Windows, run the `go build` command from step 3 again so the new version is built.)

### If something goes wrong

| What you see | What to do |
|---|---|
| `go: command not found`, or `'go' is not recognized…` | Go isn't installed yet, or the terminal was opened before installing it. Close the terminal, open a new one and try again. Still failing? Restart the computer. |
| `go.mod requires go >= 1.27.3` | Your Go is too old. Install the newest one from <https://go.dev/dl/> (step 1). |
| `permission denied: ./run.sh` (Mac/Linux) | Type `bash run.sh` instead of `./run.sh`. |
| `./run.sh: No such file or directory`, or `go.mod file not found in current directory` | The terminal isn't in the Neocortex folder. Redo step 2. |
| `address already in use` or `Only one usage of each socket address…` | Neocortex is already running in another terminal window: use that one, or stop it with Ctrl+C. To run on a different port instead: `./run.sh -addr 127.0.0.1:8081` (Windows: `.\bin\note-keeper.exe -addr 127.0.0.1:8081`) and open <http://127.0.0.1:8081>. |
| The browser says "This site can't be reached" / "Unable to connect" | The app isn't running. Check the terminal is still open and shows "Neocortex running at…". If not, do step 3 again. |
| The first start seems stuck on downloading | It needs internet the first time only. Check your connection and run the start command again. |
| Windows asks whether to allow `note-keeper.exe` through the firewall | Click **Cancel** / don't allow. Neocortex only talks to your own computer and doesn't need network access. |
| "Your session has ended. Please log in again." | You were idle for 30 minutes (or the app was restarted). Log in again; nothing was lost. |
| You forgot your password | On the login screen click **Forgot your password?** and use your recovery key. |

## For developers

```bash
./run.sh test                                  # run the test suite
./run.sh build                                 # just build bin/note-keeper
./run.sh -addr 127.0.0.1:9000 -data ~/notes    # other port / data folder
```

`run.sh` keeps Go's module cache, build cache and temp files under `.gocache/` in this folder.

## Features

- **Accounts.** Log in with a username and password. Several students can share one install; each vault is separate.
- **Notes.** Title, class or subject, tags, plain-text body. Autosaves as you type (Ctrl/Cmd+S also saves).
- **Markdown import.** Upload `.md` files with **Import .md** on the Notes page, by dropping them on the notes list, or on the Slides upload area. Each becomes an editable note.
- **Slides.** Drag-and-drop `.pdf` / `.pptx`, up to 2 GB each (whole textbooks fit). Text is extracted per page or slide. PDFs preview in the browser and open at the matching page from search; PPTX files download.
- **Notes next to slides.** Open a slide deck and click **+ Add a note** under any page (or slide) to write next to it;
  it saves as you type, and the preview jumps to that page while you write. Empty a note to remove it.
  The **Slide notes** tab lists every page note of the class, subject or everything you're viewing, grouped by deck;
  click one to open the deck at that page with the note ready to edit. Page notes are searchable too: search results
  show the page and mark matches found in **your note**. Slide cards show how many page notes a deck has.
- **Upload details.** Drop files first; they are saved right away. A window then lets you set each title, the course
  (or create one, with an optional subject), tags and a comment. Skip keeps the file name and the course you're viewing.
- **Title suggestions.** If an uploaded file has its own title, the upload window pre-fills it (editable, or switch back to the file name):
  PDF document title, PPTX document title or first-slide title, Markdown `title:` front matter or first `# Heading`.
  Placeholder titles such as "PowerPoint Presentation" or "Slide 1" are ignored, and "Microsoft PowerPoint - …" prefixes are stripped.
- **Organisation.** Each course page shows its notes and slides together, with All / Notes / Slides tabs.
  Give a course a **subject** (e.g. BUS 101 and Marketing 200 → Business) in the Subject box on its page, or when creating it at upload;
  the sidebar groups courses under their subject, and clicking a subject shows all of its courses at once.
- **Class, subject or Unlisted.** Each note and slide deck belongs to one class, to a whole subject (e.g. "Science"
  study tips that aren't about one class), or to nothing ("Unlisted"). Pick it from one dropdown in the note editor,
  the slide details and the upload window, which also lets you make a **new class** (with an optional subject) or a
  **new subject**. Subject-wide items show on the subject's page, in its search, Vocab and Flashcards.
  Unlisted items have their own **Unlisted** entry in the sidebar, and each one has an **Attach to…** button for
  filing it in a class or subject later.
- **Class dates.** Every note and slide deck has a class date (the day of the lecture it's from), shown on its card.
  It defaults to today; change it in the upload window (one per file), the note editor, or the slide details.
  Items from before this feature use the day they were added.
- **Find by date.** Type a date in the search bar: `oct 3`, `10/3` (day-first if your browser's locale writes dates
  that way), `2026-10-03`, `today`, `yesterday`, `monday`, `last friday`, `last week`, `october`, `oct 2026`, or a
  question like "did you get the notes from monday?". A date on its own lists everything from that class, newest first;
  with other words (`mitosis oct 3`, `enzymes since nov 1`) it narrows the search. A year-less date like `oct 3`
  matches that day in any year. The results page says how the date was read, with a link to search for those words as
  plain text instead (quoted words are never read as dates). **Filters** also has a From / To class-date range.
- **Vocab.** The Vocab tab lists the key terms of a course (or subject, or everything), found automatically in its notes
  and slides: words and 2–3 word phrases used at least twice, with plurals merged and everyday/lecture filler words left out.
  Phrases never span punctuation, and a line repeated word for word (deck titles, slide headers, footers) counts once.
  **Important** ranks terms that are specific to this course (rare in your other courses), used in headings, or defined
  ("X is …", "X: …"); **Most common** ranks by uses. Each term shows its **definition from your notes** when one is found,
  otherwise a sentence it's used in, each linked to the page it came from, plus every note and slide page it appears on.
  You can **star** terms (pinned to the top, with a "Starred only" filter), **write or fix a definition**, **hide** terms
  for now (Hidden terms list at the bottom, with Unhide), **delete** words that aren't vocab at all (never suggested
  again), and **add your own words** with an optional definition (outside a course page, pick a subject to add it to
  all of that subject's classes, or one class). Edits are stored per course in the encrypted
  vault; on a subject or All courses page they apply to every course the term is used in.
  Opening a note or slide from a term, or searching for a term, shows the term and its definition at the top of the page,
  where you can edit it; searching a word that isn't in Vocab offers to add it.
- **Flashcards.** The Flashcards tab turns your starred and added Vocab terms (or every term with a definition) into
  cards, one class at a time: on All courses you pick the class (or study a whole subject's classes together).
  Optionally only terms from a range of class dates. Flip a card (click or
  Space), then mark **Got it** (2 / →) or **Missed it** (1 / ←). Spaced repetition: each "got it" moves a card up a box
  and it comes back after 1, 3, 7, 14, 30, then 60 days; a missed card starts over and comes back later in the same
  session. **Definition first** shows the definition (with the term blanked out) and asks for the term. **Practice**
  goes through cards that aren't due yet without changing when they come back. Progress is saved in your vault, so it's
  in your backups too.
- **Search.** All words must match. Results with the words side by side, in the order typed, are listed first under
  **Exact phrase**, then everything else under **Contains all the words** (`is the` puts "why is the teacher…" first).
  Words of 4+ letters also match longer words (`photo` finds `photosynthesis`); shorter words only match whole words or
  their plural (`the` doesn't find "them", `cpu` finds "CPUs"). `"exact phrase"` shows only exact matches, `-exclude`.
  Commas split the search into separate phrases: `krebs cycle, ATP` needs "krebs cycle" together, plus "ATP"
  (for single words, `tree, mito` is the same as `tree mito`).
  Results across several courses are grouped by course. **Filters** (next to the search bar, and on the results page)
  narrow results by subject, class, and notes vs slides. Slide results list the matching pages with highlighted snippets.

## Security design

This is a local-use application, not an independently audited security product. Do not expose the HTTP server to the internet.


| What | How |
|---|---|
| Password check | Argon2id (64 MiB, t=3, p=4, 16-byte random salt per user). Half the 64-byte output is a login verifier, compared in constant time. |
| Encryption key | The other half of the Argon2id output is a key-encryption key that unwraps a random 256-bit data key. |
| Recovery key | 160 random bits, shown once as 8 groups of 4 characters (Crockford base32: no I, L, O or U). HKDF-SHA256 turns it into a second key-encryption key that wraps the same data key, so nothing is re-encrypted. Wrong keys count towards a lockout like wrong passwords. |
| Data at rest | Notes, slide metadata, extracted slide text and the original files are encrypted with **AES-256-GCM** under the data key, each bound to its user/file id. |
| Search index | Built only in memory from the decrypted vault. Never written to disk. |
| Sessions | Random 256-bit token in an `HttpOnly`, `SameSite=Strict` cookie. 30 min idle / 12 h absolute timeout. On logout or expiry the data key is wiped from memory. |
| Web hardening | Listens on 127.0.0.1 only, rejects non-loopback `Host` headers (DNS rebinding), requires a custom header on every write (CSRF), CSP, no-store caching. |
| Brute force | Five free attempts per username, then exponential lockout (30 s up to 15 min). Unknown usernames take the same time as wrong passwords. |
| Uploads | Encrypted as they arrive, in 1 MB pieces, and never spooled unencrypted to the OS temp folder or held whole in memory. 2 GB limit per file. File type checked by magic bytes. |

Argon2id is a password-hashing and key-derivation function, not a cipher. It turns the password into keys; AES-256-GCM does the encryption.

**Recovery key.** Creating an account shows a recovery key once, with buttons to copy it or save it as a text file.
If you forget your password, click **Forgot your password?** on the login screen and enter your username, the recovery
key and a new password. You then get a new recovery key, and the old one stops working. Accounts made before recovery keys
existed show a reminder bar until you make one. **Recovery key** in the account menu makes a new key at any time
(password needed), for example if you lost the old one; that also cancels the old one.
Keep the key off this computer (printed, written down or in a password manager). Anyone with it and your username can
open your notes. Without the password *and* without the recovery key, the data can't be recovered: there's no back door.
Changing the password while logged in is instant: only the wrapped key is re-encrypted, and the recovery key keeps working.

Usernames are stored in plain text in `data/accounts.json`, because the salt must be looked up before login.

## Storage

- **Original files** (`blobs/<id>.enc`) are stored exactly as uploaded, encrypted in 1 MB pieces (chunks). Each
  chunk has its own nonce and tag (28 bytes per MB), so a 40 MB PDF takes 40 MB. They aren't compressed: PDFs and
  PPTX are already compressed inside, and downloads return the identical file.
  - Files up to **2 GB** are accepted (a big textbook PDF is usually 20–300 MB). Uploads stream straight into
    encrypted chunks, so memory use stays small however big the file is.
  - The PDF viewer asks for just the parts it needs (HTTP range requests), so opening page 800 of a book decrypts a
    few MB, not the whole file.
  - Each chunk is tied to its file, its position and whether it is the last one. Reordered, swapped, missing or
    cut-off chunks are detected and the file is reported as damaged instead of being shown wrong.
  - Files uploaded before chunking (one encrypted piece) still open as they are.
- **Extracted slide text** (`blobs/<id>.text.enc`) is kept in its own file per deck, compressed (typically 3–5× smaller)
  and then encrypted.
- **The vault** (`vault.enc`: notes, slide details, subjects, vocab edits) is compressed and encrypted. Because slide text
  isn't in it, saving a note rewrites a few KB however many textbooks you've uploaded.
- Vaults from older versions (text inside the vault, uncompressed) are converted automatically at login. The new text
  files are written before the vault is rewritten, so an interruption loses nothing.

## Backup and restore

- **Download backup** (account menu) saves a single `.ncbackup` file with everything in your account: notes,
  slide decks, extracted text, subjects and vocab. It's built from the already-encrypted files, so nothing is
  decrypted to make it, and its size is about the same as your data folder.
- **Restore backup** (login screen) takes the file and the password you had *when you made the backup*. You can
  give a new username, e.g. to restore next to an existing account. Restore checks the password and decrypts every
  file in the backup before anything is added, so a damaged or tampered file is refused rather than half-restored.
- The file is as safe to keep on a USB stick or cloud drive as the data folder itself: without the password it
  can only be attacked by guessing, and Argon2id makes each guess slow and memory-hungry. Use a strong password.
- Changing your password later doesn't change old backups: they still open with the old password.
- Restoring a backup needs that password; the recovery key can't be used to restore. Once restored, the account's
  recovery key is the one it had when the backup was made.

## How it was tested

Besides the automated tests (`./run.sh test`: encryption, tampering, every API, search, vocab, flashcards,
recovery keys, backups), the app was load-tested with a simulated student far bigger than a real one. The tool is
`tools/stress` (see the comment at its top); the figures below are historical results from the original development run, not independently reproduced for this source release.

**The account.** 8 years of a student, times 3, was the target (240 classes in 24 subjects). The run was stopped
early to save time, at about 1.5× an 8-year student:

| What | Amount |
|---|---|
| Classes / subjects | 240 / 24, each class given its subject |
| Notes | 6,000 (about 3 KB each, with headings, lists and definitions), 150 of them unlisted and 150 on a whole subject |
| Lecture decks | 1,800 generated PDFs and PowerPoints, 12–41 pages each |
| A real textbook | a locally supplied textbook (8.6 MB, 385 pages) uploaded **119 times** |
| Vocab | 300 words typed in with definitions, 100 found terms starred, defined or hidden |
| Other | 165 notes on slide pages, 300 flashcard reviews, 100 note edits, 20 notes and 10 decks deleted |
| On disk | 1.06 GB encrypted |

**Speed with that account** (one laptop-class machine, server and test on the same computer):

| Action | Time |
|---|---|
| Open a class, the library list, the tab counts | 2–10 ms |
| Search: a word in 119 textbooks / an exact phrase / one class | 34 ms / 39 ms / 5 ms |
| Search: a very common word across everything | ~0.3 s |
| Vocab or flashcards of one class | 7 ms (first time after a change: up to 50 ms) |
| Vocab of a subject | 8 ms (first time after a change: ~0.4 s) |
| Vocab of all classes | 10 ms (**first time after a change: ~12 s**, see below) |
| Save a note, star a term, review a flashcard, add a page note | 80–190 ms |
| Upload the 8.6 MB textbook | ~4.5 s (reading its text) |
| Open page 200 of a textbook (PDF range request) | 2 ms |
| Log in | 1.5 s (reads and indexes everything) |
| Back up the whole account (1 GB) / restore it on a new install | 1.2 s / 4.3 s |
| Change password / recover with the recovery key | 0.24 s / 0.08 s |

**Checked on the full account, all passed:** 123 sampled notes and decks found by a word that's only in them, at the
right page; a book copy downloads byte-for-byte identical; notes on slide pages are searchable; counts of notes,
unlisted items and page notes are right; attaching an unlisted note works; vocab and flashcards keep the words typed
in, stars and review history; the old password stops working after a change; a used recovery key stops working, a
new one (typed in lower case with spaces) works, and all data is still readable; the backup restores on a fresh
install with every note and deck, and search works there.

**What the test changed.** The first runs showed search and vocab slowing down in a straight line as textbooks
were added (about 9 s per search and nearly a minute for vocab at 300 copies). Search now scans text kept in lower
case between searches, on all cores (about 26× faster); vocab remembers which words each class uses, scans classes
in parallel, and reuses results until something changes. The library shows the newest 200 cards with a
**Show more** button instead of drawing thousands at once, and the Vocab / Flashcards / Slide notes tabs no longer
download every note just to show the counts. A page that takes more than a moment now shows **Loading…**, and
moving to another page cancels the slow one.

**Known limits at this size.** Vocab of *all classes* (or a big subject) is slow the first time after anything
changes: about 12 s with 119 textbooks. While it runs, the server briefly uses a few GB of memory (about 0.5 GB
otherwise). One class at a time is always fast. Each save rewrites the encrypted vault, so with thousands of notes a
save takes 0.1–0.2 s.

The original textbook PDF is not distributed in this repository. Optional performance tests currently expect a local file named `100_Go_Mistakes_and_How_to_Avoid_Them.pdf`; the ordinary test suite does not require it. Use only materials you are authorized to use.

## Layout

```
main.go                      flags, HTTP server
internal/vaultcrypto/        Argon2id key derivation, AES-GCM seal/open
internal/store/              accounts + encrypted per-user vault and slide blobs
internal/extract/            PDF / PPTX text extraction
internal/search/             query parsing and ranking
internal/vocab/              key-term detection for the Vocab tab
internal/server/             JSON API, sessions, security middleware (+ end-to-end tests)
internal/perf/               search / vocab timings on copies of a real textbook (NK_PERF=1)
tools/stress/                load test: builds a huge account through the API and times it
web/static/                  HTML/CSS/JS frontend, embedded into the binary
data/                        created at first run: accounts.json, users/<id>/vault.enc,
                             users/<id>/blobs/<sid>.enc (files) and <sid>.text.enc (page text)
```

## Limitations

- Image-only slides (scanned PDFs, pictures of text) have no extractable text, so only their title, tags and comment are searchable.
- PPTX speaker notes are not indexed. Slide order follows the slide file numbering, which matches presentation order unless slides were reordered heavily.
- Notes are plain text (no rich formatting).

## Development and provenance

This project was created through human-directed AI coding agents. The project owner defined the requirements, directed feature development, requested testing, identified issues, and guided fixes. The initial source implementation was generated entirely by AI.
