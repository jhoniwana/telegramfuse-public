package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/styling"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/term"
)

const (
	// Config file for remembering last channel
	configFile = ".telegramfs_config.json"

	// Chunk size for downloads (4MB)
	chunkSize = 4 * 1024 * 1024

	// Cache directory for downloaded chunks
	cacheDir = ".telegramfs_cache"
)

func getEnvRequired(key string) string {
	val := os.Getenv(key)
	if val == "" {
		log.Fatalf("Environment variable %s is required. Set it before running.\n", key)
	}
	return val
}

func getAPIID() int {
	id := getEnvRequired("TELEGRAM_API_ID")
	var apiID int
	fmt.Sscanf(id, "%d", &apiID)
	return apiID
}

var isInteractive = term.IsTerminal(int(os.Stdin.Fd()))

// Terminal authentication handler
type termAuth struct {
	mu    sync.Mutex
	codes chan string
}

func NewTermAuth() *termAuth {
	return &termAuth{codes: make(chan string, 1)}
}

func (a *termAuth) Phone(ctx context.Context) (string, error) {
	phone := getEnvRequired("TELEGRAM_PHONE")
	log.Printf("Using phone: %s", phone)
	return phone, nil
}

func (a *termAuth) Code(ctx context.Context, sentCode *tg.AuthSentCode) (string, error) {
	fmt.Printf("Enter Telegram code: ")
	var code string
	fmt.Scanln(&code)
	code = strings.TrimSpace(code)
	log.Printf("Input code: %s", code)
	return code, nil
}

func (a *termAuth) Password(ctx context.Context) (string, error) {
	fmt.Printf("Enter 2FA password: ")
	var password string
	fmt.Scanln(&password)
	password = strings.TrimSpace(password)
	log.Println("Using 2FA password")
	return password, nil
}

func (a *termAuth) SignUp(ctx context.Context) (auth.UserInfo, error) {
	return auth.UserInfo{}, fmt.Errorf("sign up not supported")
}

func (a *termAuth) AcceptTermsOfService(ctx context.Context, tos tg.HelpTermsOfService) error {
	return nil
}

// Inode metadata structure
type Inode struct {
	Inode  uint64
	Parent uint64
	Mode   uint32
	Size   int64
	Mtime  int64
	Atime  int64
	Ctime  int64
	Name   string
}

// FileDB manages SQLite database for filesystem metadata
type FileDB struct {
	db *sql.DB
}

func NewFileDB(path string) (*FileDB, error) {
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}
	return &FileDB{db: db}, nil
}

func (d *FileDB) Init() error {
	schema := `
		CREATE TABLE IF NOT EXISTS inodes (
			inode INTEGER PRIMARY KEY,
			parent INTEGER NOT NULL,
			mode INTEGER NOT NULL,
			size INTEGER DEFAULT 0,
			mtime INTEGER,
			atime INTEGER,
			ctime INTEGER,
			name TEXT DEFAULT '',
			telegram_message_id INTEGER,
			telegram_file_ref TEXT,
			channel_id INTEGER DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS chunks (
			inode INTEGER NOT NULL,
			chunk_index INTEGER NOT NULL,
			message_id INTEGER NOT NULL,
			file_ref TEXT,
			PRIMARY KEY (inode, chunk_index)
		);
	`
	_, err := d.db.Exec(schema)
	return err
}

func (d *FileDB) ClearChannel(channelID int64) error {
	_, err := d.db.Exec("DELETE FROM inodes WHERE channel_id = ? OR (channel_id = 0 AND telegram_message_id IS NOT NULL)", channelID)
	if err != nil {
		return err
	}
	_, err = d.db.Exec("DELETE FROM chunks")
	return err
}

func (d *FileDB) CreateRoot() error {
	_, err := d.db.Exec(`
		INSERT OR IGNORE INTO inodes (inode, parent, mode, size, mtime, atime, ctime, name) 
		VALUES (1, 1, ?, 0, ?, ?, ?, '')
	`, fuse.S_IFDIR|0755, time.Now().UnixNano(), time.Now().UnixNano(), time.Now().UnixNano())
	return err
}

func (d *FileDB) CreateInode(inode, parent uint64, mode uint32, name string) error {
	now := time.Now().UnixNano()
	_, err := d.db.Exec(
		"INSERT OR REPLACE INTO inodes (inode, parent, mode, size, mtime, atime, ctime, name) VALUES (?, ?, ?, 0, ?, ?, ?, ?)",
		inode, parent, mode, now, now, now, name,
	)
	return err
}

func (d *FileDB) CreateInodeForChannel(inode, parent uint64, mode uint32, name string, channelID int64) error {
	now := time.Now().UnixNano()
	_, err := d.db.Exec(
		"INSERT OR REPLACE INTO inodes (inode, parent, mode, size, mtime, atime, ctime, name, channel_id) VALUES (?, ?, ?, 0, ?, ?, ?, ?, ?)",
		inode, parent, mode, now, now, now, name, channelID,
	)
	return err
}

func (d *FileDB) GetInode(inode uint64) (*Inode, error) {
	row := d.db.QueryRow("SELECT inode, parent, mode, size, mtime, atime, ctime, name FROM inodes WHERE inode=?", inode)

	var i Inode
	err := row.Scan(&i.Inode, &i.Parent, &i.Mode, &i.Size, &i.Mtime, &i.Atime, &i.Ctime, &i.Name)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("inode not found")
	}
	if err != nil {
		return nil, err
	}
	return &i, nil
}

func (d *FileDB) DeleteInode(inode uint64) error {
	_, err := d.db.Exec("DELETE FROM inodes WHERE inode=?", inode)
	_, _ = d.db.Exec("DELETE FROM chunks WHERE inode=?", inode)
	return err
}

func (d *FileDB) UpdateSize(inode uint64, size int64) error {
	now := time.Now().UnixNano()
	_, err := d.db.Exec("UPDATE inodes SET size=?, mtime=? WHERE inode=?", size, now, inode)
	return err
}

func (d *FileDB) GetChild(parent uint64, name string) (uint64, uint32, error) {
	row := d.db.QueryRow("SELECT inode, mode FROM inodes WHERE parent=? AND name=?", parent, name)

	var inode uint64
	var mode uint32
	err := row.Scan(&inode, &mode)
	if err == sql.ErrNoRows {
		return 0, 0, fmt.Errorf("child not found")
	}
	if err != nil {
		return 0, 0, err
	}
	return inode, mode, nil
}

func (d *FileDB) GetChildren(parent uint64) (map[string]uint64, error) {
	rows, err := d.db.Query("SELECT name, inode FROM inodes WHERE parent=? AND name!='' ORDER BY name", parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	children := make(map[string]uint64)
	for rows.Next() {
		var name string
		var inode uint64
		if err := rows.Scan(&name, &inode); err != nil {
			return nil, err
		}
		children[name] = inode
	}
	return children, nil
}

func (d *FileDB) AddChild(parent uint64, name string, childInode uint64) error {
	now := time.Now().UnixNano()
	_, err := d.db.Exec(
		"UPDATE inodes SET name=?, parent=?, mtime=?, atime=?, ctime=? WHERE inode=?",
		name, parent, now, now, now, childInode,
	)
	return err
}

func (d *FileDB) SetTelegramFile(inode uint64, messageID int64, fileRef string) error {
	_, err := d.db.Exec(
		"UPDATE inodes SET telegram_message_id=?, telegram_file_ref=? WHERE inode=?",
		messageID, fileRef, inode,
	)
	return err
}

func (d *FileDB) SetTelegramFileForInode(messageID int64, fileRef string) error {
	_, err := d.db.Exec(
		"UPDATE inodes SET telegram_file_ref=? WHERE telegram_message_id=?",
		fileRef, messageID,
	)
	return err
}

func (d *FileDB) GetTelegramFile(inode uint64) (int64, string, error) {
	row := d.db.QueryRow("SELECT telegram_message_id, telegram_file_ref FROM inodes WHERE inode=?", inode)
	var msgID int64
	var fileRef string
	err := row.Scan(&msgID, &fileRef)
	if err == sql.ErrNoRows {
		return 0, "", fmt.Errorf("telegram file not found")
	}
	if err != nil {
		return 0, "", err
	}
	return msgID, fileRef, nil
}

func (d *FileDB) SetChunk(inode uint64, chunkIndex int, messageID int64, fileRef string) error {
	_, err := d.db.Exec(
		"INSERT OR REPLACE INTO chunks (inode, chunk_index, message_id, file_ref) VALUES (?, ?, ?, ?)",
		inode, chunkIndex, messageID, fileRef,
	)
	return err
}

func (d *FileDB) GetChunks(inode uint64) ([]struct {
	ChunkIndex int
	MessageID  int64
	FileRef    string
}, error) {
	rows, err := d.db.Query(
		"SELECT chunk_index, message_id, file_ref FROM chunks WHERE inode=? ORDER BY chunk_index",
		inode,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var chunks []struct {
		ChunkIndex int
		MessageID  int64
		FileRef    string
	}
	for rows.Next() {
		var c struct {
			ChunkIndex int
			MessageID  int64
			FileRef    string
		}
		if err := rows.Scan(&c.ChunkIndex, &c.MessageID, &c.FileRef); err != nil {
			return nil, err
		}
		chunks = append(chunks, c)
	}
	return chunks, nil
}

func (d *FileDB) GetNextInode() (uint64, error) {
	row := d.db.QueryRow("SELECT MAX(inode) FROM inodes")
	var maxInode sql.NullInt64
	err := row.Scan(&maxInode)
	if err != nil {
		return 0, err
	}
	if maxInode.Valid {
		return uint64(maxInode.Int64) + 1, nil
	}
	return fuse.FUSE_ROOT_ID + 1, nil
}

// TelegramFS implements the FUSE filesystem
type TelegramFS struct {
	db          *FileDB
	client      *telegram.Client
	api         *tg.Client
	uploader    *uploader.Uploader
	downloader  *downloader.Downloader
	channelID   int64
	accessHash  int64
	mu          sync.RWMutex
	cachePath   string
}

func NewTelegramFS(dbPath string, client *telegram.Client, api *tg.Client, channelID int64, accessHash int64) (*TelegramFS, error) {
	db, err := NewFileDB(dbPath)
	if err != nil {
		return nil, err
	}
	if err := db.Init(); err != nil {
		return nil, err
	}
	if err := db.CreateRoot(); err != nil {
		return nil, err
	}

	// Create uploader with concurrent threads for faster uploads
	up := uploader.NewUploader(api).WithThreads(8)

	// Create downloader
	dl := downloader.NewDownloader()

	// Create cache directory
	cachePath := filepath.Join(".", cacheDir)
	if err := os.MkdirAll(cachePath, 0755); err != nil {
		return nil, err
	}

	tfs := &TelegramFS{
		db:         db,
		client:     client,
		api:        api,
		uploader:   up,
		downloader: dl,
		channelID:  channelID,
		accessHash: accessHash,
		cachePath:  cachePath,
	}
	return tfs, nil
}

// RootNode represents the root directory
type RootNode struct {
	fs.Inode
	tfs *TelegramFS
}

var _ = (fs.NodeGetattrer)((*RootNode)(nil))
var _ = (fs.NodeLookuper)((*RootNode)(nil))
var _ = (fs.NodeReaddirer)((*RootNode)(nil))
var _ = (fs.NodeMkdirer)((*RootNode)(nil))
var _ = (fs.NodeUnlinker)((*RootNode)(nil))
var _ = (fs.NodeCreater)((*RootNode)(nil))
var _ = (fs.NodeStatfser)((*RootNode)(nil))
var _ = (fs.NodeRenamer)((*RootNode)(nil))

func (node *RootNode) Getattr(ctx context.Context, f fs.FileHandle, a *fuse.AttrOut) syscall.Errno {
	a.Ino = node.StableAttr().Ino
	a.Mode = fuse.S_IFDIR | 0555
	a.Nlink = 2
	a.Atime = uint64(time.Now().Unix())
	a.Mtime = uint64(time.Now().Unix())
	a.Ctime = uint64(time.Now().Unix())
	return 0
}

func (node *RootNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	tfs := node.tfs
	parentID := node.StableAttr().Ino
	if parentID == 0 {
		parentID = fuse.FUSE_ROOT_ID
	}

	if name == "." {
		out.Ino = parentID
		out.NodeId = parentID
		out.Mode = fuse.S_IFDIR | 0555
		return &node.Inode, 0
	}

	if name == ".." {
		if parentID == fuse.FUSE_ROOT_ID {
			out.Ino = fuse.FUSE_ROOT_ID
			out.NodeId = fuse.FUSE_ROOT_ID
		} else {
			parent, _ := tfs.db.GetInode(parentID)
			if parent != nil {
				out.Ino = parent.Parent
				out.NodeId = parent.Parent
			}
		}
		out.Mode = fuse.S_IFDIR | 0555
		return node.NewInode(ctx, &RootNode{tfs: tfs}, fs.StableAttr{Ino: out.NodeId}), 0
	}

	inode, mode, err := tfs.db.GetChild(parentID, name)
	if err != nil {
		return nil, syscall.ENOENT
	}

	out.Ino = inode
	out.NodeId = inode
	out.Mode = mode

	nodeData, _ := tfs.db.GetInode(inode)
	if nodeData != nil {
		out.Size = uint64(nodeData.Size)
		out.Mtime = uint64(nodeData.Mtime / 1e9)
	}

	if mode&fuse.S_IFDIR != 0 {
		return node.NewInode(ctx, &RootNode{tfs: tfs}, fs.StableAttr{Ino: inode}), 0
	}
	return node.NewInode(ctx, &FileNode{inode: inode, tfs: tfs}, fs.StableAttr{Ino: inode}), 0
}

func (node *RootNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	tfs := node.tfs
	inodeID := node.StableAttr().Ino
	if inodeID == 0 {
		inodeID = fuse.FUSE_ROOT_ID
	}

	children, err := tfs.db.GetChildren(inodeID)
	if err != nil {
		log.Printf("Readdir ERROR: GetChildren failed for inode %d: %v", inodeID, err)
		return nil, syscall.EIO
	}

	log.Printf("Readdir: inode=%d, found %d children", inodeID, len(children))

	entries := []fuse.DirEntry{
		{Ino: inodeID, Name: ".", Mode: fuse.S_IFDIR},
	}
	if inodeID != fuse.FUSE_ROOT_ID {
		parent, _ := tfs.db.GetInode(inodeID)
		if parent != nil {
			entries = append(entries, fuse.DirEntry{Ino: parent.Parent, Name: "..", Mode: fuse.S_IFDIR})
		}
	}

	// Sort names for consistent ordering
	names := make([]string, 0, len(children))
	for name := range children {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		childInode := children[name]
		childData, _ := tfs.db.GetInode(childInode)
		mode := uint32(fuse.S_IFREG)
		if childData != nil {
			mode = childData.Mode
		}
		log.Printf("Readdir: adding entry name=%s inode=%d mode=%o", name, childInode, mode)
		entries = append(entries, fuse.DirEntry{Ino: childInode, Name: name, Mode: mode})
	}

	return fs.NewListDirStream(entries), 0
}

func (node *RootNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	tfs := node.tfs
	tfs.mu.Lock()
	defer tfs.mu.Unlock()

	parentID := node.StableAttr().Ino
	if parentID == 0 {
		parentID = fuse.FUSE_ROOT_ID
	}

	newInode, err := tfs.db.GetNextInode()
	if err != nil {
		return nil, syscall.EIO
	}

	if err := tfs.db.CreateInode(newInode, parentID, fuse.S_IFDIR|mode, name); err != nil {
		return nil, syscall.EIO
	}
	if err := tfs.db.AddChild(parentID, name, newInode); err != nil {
		return nil, syscall.EIO
	}

	out.NodeId = newInode
	out.Ino = newInode
	out.Mode = fuse.S_IFDIR | mode
	out.SetAttrTimeout(time.Minute)

	return node.NewInode(ctx, &RootNode{tfs: tfs}, fs.StableAttr{Ino: newInode}), 0
}

func (node *RootNode) Unlink(ctx context.Context, name string) syscall.Errno {
	tfs := node.tfs
	tfs.mu.Lock()
	defer tfs.mu.Unlock()

	parentID := node.StableAttr().Ino
	if parentID == 0 {
		parentID = fuse.FUSE_ROOT_ID
	}
	inode, _, err := tfs.db.GetChild(parentID, name)
	if err != nil {
		return syscall.ENOENT
	}

	if err := tfs.db.DeleteInode(inode); err != nil {
		return syscall.EIO
	}

	return 0
}

func (node *RootNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	tfs := node.tfs
	tfs.mu.Lock()
	defer tfs.mu.Unlock()

	parentID := node.StableAttr().Ino
	if parentID == 0 {
		parentID = fuse.FUSE_ROOT_ID
	}

	newInode, err := tfs.db.GetNextInode()
	if err != nil {
		return nil, nil, 0, syscall.EIO
	}

	if err := tfs.db.CreateInode(newInode, parentID, fuse.S_IFREG|mode, name); err != nil {
		return nil, nil, 0, syscall.EIO
	}
	if err := tfs.db.AddChild(parentID, name, newInode); err != nil {
		return nil, nil, 0, syscall.EIO
	}

	out.NodeId = newInode
	out.Ino = newInode
	out.Mode = fuse.S_IFREG | mode

	handle := &FileHandle{inode: newInode, tfs: tfs, buffer: make([]byte, 0)}
	return node.NewInode(ctx, &FileNode{inode: newInode, tfs: tfs}, fs.StableAttr{Ino: newInode}), handle, 0, 0
}

func (node *RootNode) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	out.Blocks = 1000000
	out.Bfree = 500000
	out.Bavail = 500000
	out.Files = 10000
	out.Ffree = 5000
	out.Bsize = 4096
	out.NameLen = 255
	return 0
}

func (node *RootNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	tfs := node.tfs
	tfs.mu.Lock()
	defer tfs.mu.Unlock()

	parentID := node.StableAttr().Ino
	if parentID == 0 {
		parentID = fuse.FUSE_ROOT_ID
	}

	// Find old inode
	oldInode, _, err := tfs.db.GetChild(parentID, name)
	if err != nil {
		log.Printf("Rename: old file '%s' not found", name)
		return syscall.ENOENT
	}

	// Check if new name already exists
	_, _, err = tfs.db.GetChild(parentID, newName)
	if err == nil {
		log.Printf("Rename: new name '%s' already exists", newName)
		return syscall.EEXIST
	}

	// Update name in database
	now := time.Now().UnixNano()
	_, err = tfs.db.db.Exec(
		"UPDATE inodes SET name=?, mtime=?, atime=?, ctime=? WHERE inode=?",
		newName, now, now, now, oldInode,
	)
	if err != nil {
		log.Printf("Rename: failed to update database: %v", err)
		return syscall.EIO
	}

	log.Printf("Renamed '%s' -> '%s' (inode: %d)", name, newName, oldInode)
	return 0
}

// FileNode represents a file
type FileNode struct {
	fs.Inode
	inode uint64
	tfs   *TelegramFS
}

var _ = (fs.NodeGetattrer)((*FileNode)(nil))
var _ = (fs.NodeOpener)((*FileNode)(nil))

func (node *FileNode) Getattr(ctx context.Context, f fs.FileHandle, a *fuse.AttrOut) syscall.Errno {
	nodeData, err := node.tfs.db.GetInode(node.inode)
	if err != nil {
		return syscall.ENOENT
	}

	a.Ino = node.inode
	a.Size = uint64(nodeData.Size)
	a.Mtime = uint64(nodeData.Mtime / 1e9)
	a.Atime = uint64(nodeData.Atime / 1e9)
	a.Ctime = uint64(nodeData.Ctime / 1e9)
	a.Mode = nodeData.Mode
	a.Nlink = 1

	return 0
}

func (node *FileNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	fh := &FileHandle{inode: node.inode, tfs: node.tfs}

	// For large files, download to local cache on open
	nodeData, err := node.tfs.db.GetInode(node.inode)
	if err == nil && nodeData.Size > 1024*1024 { // > 1MB
		msgID, fileRef, _ := node.tfs.db.GetTelegramFile(node.inode)
		if msgID != 0 {
			cacheFile := filepath.Join(node.tfs.cachePath, fmt.Sprintf("%d_%d", node.inode, msgID))

			// Check if already cached
			if _, err := os.Stat(cacheFile); os.IsNotExist(err) {
				// Download to cache
				log.Printf("Downloading file %s to cache...", nodeData.Name)
				loc, err := node.tfs.getFreshLocation(ctx, msgID, fileRef)
				if err == nil {
					f, err := os.Create(cacheFile)
					if err == nil {
						_, err = node.tfs.downloader.Download(node.tfs.api, loc).
							WithThreads(4).
							Parallel(ctx, f)
						f.Close()
						if err != nil {
							log.Printf("Download error: %v", err)
							os.Remove(cacheFile)
						} else {
							log.Printf("Downloaded %s to cache (%d bytes)", nodeData.Name, nodeData.Size)
						}
					}
				}
			}

			// Open cached file
			if f, err := os.Open(cacheFile); err == nil {
				fh.localFile = f
				fh.fileSize = nodeData.Size
			}
		}
	}

	return fh, 0, 0
}

// FileHandle implements file read/write operations
type FileHandle struct {
	inode       uint64
	tfs         *TelegramFS
	buffer      []byte
	msgID       int64
	fileRef     string
	fileSize    int64
	refreshed   bool        // Track if we already refreshed
	localFile   *os.File    // Local cached file for streaming
}

var _ = (fs.FileReader)((*FileHandle)(nil))
var _ = (fs.FileWriter)((*FileHandle)(nil))
var _ = (fs.FileReleaser)((*FileHandle)(nil))

func (fh *FileHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	// If we have a local cached file, read from it
	if fh.localFile != nil {
		buf := make([]byte, len(dest))
		n, err := fh.localFile.ReadAt(buf, off)
		if err != nil && err.Error() != "EOF" {
			// Try to handle EOF properly
			if n > 0 {
				return fuse.ReadResultData(buf[:n]), 0
			}
			return fuse.ReadResultData([]byte{}), 0
		}
		return fuse.ReadResultData(buf[:n]), 0
	}

	// Small file - read from buffer or download
	tfs := fh.tfs

	// Initialize on first read
	if fh.fileSize == 0 {
		nodeData, err := tfs.db.GetInode(fh.inode)
		if err != nil {
			return fuse.ReadResultData([]byte{}), syscall.ENOENT
		}
		fh.msgID, fh.fileRef, _ = tfs.db.GetTelegramFile(fh.inode)
		fh.fileSize = nodeData.Size
	}

	// Check if we've reached EOF
	if off >= fh.fileSize {
		return fuse.ReadResultData([]byte{}), 0
	}

	// Calculate how much to read
	toRead := int64(len(dest))
	if off+toRead > fh.fileSize {
		toRead = fh.fileSize - off
	}
	if toRead <= 0 {
		return fuse.ReadResultData([]byte{}), 0
	}

	// Download the data using the proper downloader
	loc, err := tfs.getFreshLocation(ctx, fh.msgID, fh.fileRef)
	if err != nil {
		log.Printf("Download error (get location): %v", err)
		return fuse.ReadResultData([]byte{}), syscall.EIO
	}

	// Download to a buffer using bytes.Buffer which implements io.WriterAt
	buf := make([]byte, toRead)
	w := &bytesWriter{buf}
	_, err = tfs.downloader.Download(tfs.api, loc).
		WithThreads(2).
		Parallel(ctx, w)
	if err != nil {
		log.Printf("Download error: %v", err)
		return fuse.ReadResultData([]byte{}), syscall.EIO
	}

	return fuse.ReadResultData(buf), 0
}

// bytesWriter implements io.WriterAt for a byte slice
type bytesWriter struct {
	data []byte
}

func (w *bytesWriter) WriteAt(p []byte, off int64) (int, error) {
	return copy(w.data[off:], p), nil
}

func (fh *FileHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	tfs := fh.tfs
	tfs.mu.Lock()
	defer tfs.mu.Unlock()

	newLen := int(off) + len(data)
	if newLen > len(fh.buffer) {
		newBuf := make([]byte, newLen)
		copy(newBuf, fh.buffer)
		copy(newBuf[int(off):], data)
		fh.buffer = newBuf
	} else {
		copy(fh.buffer[int(off):], data)
	}

	return uint32(len(data)), 0
}

func (fh *FileHandle) Release(ctx context.Context) syscall.Errno {
	// Close local file if open
	if fh.localFile != nil {
		fh.localFile.Close()
	}

	// Handle upload for written files
	tfs := fh.tfs
	tfs.mu.Lock()
	defer tfs.mu.Unlock()

	if len(fh.buffer) > 0 {
		log.Printf("Uploading file inode %d, size %d bytes", fh.inode, len(fh.buffer))

		nodeData, err := tfs.db.GetInode(fh.inode)
		if err != nil {
			return syscall.ENOENT
		}

		filename := nodeData.Name
		if filename == "" {
			filename = "unnamed_file"
		}

		msgID, err := tfs.uploadFile(ctx, fh.buffer, filename)
		if err != nil {
			log.Printf("Error uploading file: %v", err)
			return syscall.EIO
		}

		if err := tfs.db.UpdateSize(fh.inode, int64(len(fh.buffer))); err != nil {
			return syscall.EIO
		}
		if err := tfs.db.SetTelegramFile(fh.inode, msgID, ""); err != nil {
			return syscall.EIO
		}

		log.Printf("File uploaded successfully: %s", filename)
	}

	return 0
}

// getFreshLocation gets a fresh file location by re-fetching the message
func (tfs *TelegramFS) getFreshLocation(ctx context.Context, msgID int64, oldFileRef string) (tg.InputFileLocationClass, error) {
	result, err := tfs.api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: &tg.InputChannel{
			ChannelID:  tfs.channelID,
			AccessHash: tfs.accessHash,
		},
		ID: []tg.InputMessageClass{&tg.InputMessageID{ID: int(msgID)}},
	})
	if err != nil {
		log.Printf("Warning: could not refresh message %d via ChannelsGetMessages: %v", msgID, err)
		return tfs.getFromHistory(ctx, msgID, oldFileRef)
	}

	if msgs, ok := result.(*tg.MessagesChannelMessages); ok {
		for _, msg := range msgs.Messages {
			if m, ok := msg.(*tg.Message); ok && m.ID == int(msgID) {
				return tfs.extractFileLocation(m, msgID, oldFileRef)
			}
		}
	}

	if msgs, ok := result.(*tg.MessagesMessages); ok {
		for _, msg := range msgs.Messages {
			if m, ok := msg.(*tg.Message); ok && m.ID == int(msgID) {
				return tfs.extractFileLocation(m, msgID, oldFileRef)
			}
		}
	}

	return &tg.InputDocumentFileLocation{
		ID:            msgID,
		AccessHash:    0,
		FileReference: []byte(oldFileRef),
	}, nil
}

// getFromHistory tries to get fresh reference by scanning recent channel history
func (tfs *TelegramFS) getFromHistory(ctx context.Context, msgID int64, oldFileRef string) (tg.InputFileLocationClass, error) {
	req := &tg.MessagesGetHistoryRequest{
		Peer: &tg.InputPeerChannel{
			ChannelID:  tfs.channelID,
			AccessHash: tfs.accessHash,
		},
		Limit:     100,
		OffsetID:  int(msgID) + 1,
		AddOffset: 0,
	}

	result, err := tfs.api.MessagesGetHistory(ctx, req)
	if err != nil {
		log.Printf("Warning: could not get history for refresh: %v", err)
		return &tg.InputDocumentFileLocation{
			ID:            msgID,
			AccessHash:    0,
			FileReference: []byte(oldFileRef),
		}, nil
	}

	if msgs, ok := result.(*tg.MessagesChannelMessages); ok {
		for _, msg := range msgs.Messages {
			if m, ok := msg.(*tg.Message); ok && m.ID == int(msgID) {
				return tfs.extractFileLocation(m, msgID, oldFileRef)
			}
		}
	}

	return &tg.InputDocumentFileLocation{
		ID:            msgID,
		AccessHash:    0,
		FileReference: []byte(oldFileRef),
	}, nil
}

// extractFileLocation extracts file location from a message
func (tfs *TelegramFS) extractFileLocation(m *tg.Message, msgID int64, oldFileRef string) (tg.InputFileLocationClass, error) {
	switch media := m.Media.(type) {
	case *tg.MessageMediaDocument:
		if doc, ok := media.Document.(*tg.Document); ok {
			freshRef := string(doc.FileReference)
			if freshRef != oldFileRef {
				tfs.db.SetTelegramFileForInode(msgID, freshRef)
				log.Printf("Refreshed file reference for message %d", msgID)
			}
			return &tg.InputDocumentFileLocation{
				ID:            doc.ID,
				AccessHash:    doc.AccessHash,
				FileReference: doc.FileReference,
			}, nil
		}
	case *tg.MessageMediaPhoto:
		if photo, ok := media.Photo.(*tg.Photo); ok {
			freshRef := string(photo.FileReference)
			if freshRef != oldFileRef {
				tfs.db.SetTelegramFileForInode(msgID, freshRef)
				log.Printf("Refreshed photo reference for message %d", msgID)
			}
			return &tg.InputPhotoFileLocation{
				ID:            photo.ID,
				AccessHash:    photo.AccessHash,
				FileReference: photo.FileReference,
				ThumbSize:     "",
			}, nil
		}
	}

	return &tg.InputDocumentFileLocation{
		ID:            msgID,
		AccessHash:    0,
		FileReference: []byte(oldFileRef),
	}, nil
}

// uploadFile uploads a file to Telegram using the concurrent uploader
func (tfs *TelegramFS) uploadFile(ctx context.Context, data []byte, filename string) (int64, error) {
	startTime := time.Now()

	log.Printf("Uploading %s (%d bytes) with 8 concurrent threads", filename, len(data))

	// Create progress tracker
	prog := &uploadProgress{
		startTime: time.Now(),
		lastLog:   time.Now(),
	}

	// Upload using gotd's concurrent uploader
	up := tfs.uploader.WithProgress(prog)

	inputFile, err := up.FromBytes(ctx, filename, data)
	if err != nil {
		return 0, fmt.Errorf("upload failed: %w", err)
	}

	// Detect media type from filename extension
	ext := strings.ToLower(filepath.Ext(filename))
	var msg message.MediaOption

	switch ext {
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".webm", ".m4v":
		msg = message.UploadedDocument(inputFile, styling.Plain(filename)).
			MIME("video/mp4").
			Video()
	case ".mp3", ".ogg", ".flac", ".wav", ".aac":
		msg = message.UploadedDocument(inputFile, styling.Plain(filename)).
			Audio()
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp":
		msg = message.UploadedPhoto(inputFile)
	default:
		msg = message.UploadedDocument(inputFile, styling.Plain(filename))
	}

	// Send message with file to channel
	sender := message.NewSender(tfs.api).To(&tg.InputPeerChannel{
		ChannelID:  tfs.channelID,
		AccessHash: tfs.accessHash,
	})

	_, err = sender.Media(ctx, msg)
	if err != nil {
		return 0, fmt.Errorf("failed to send media: %w", err)
	}

	elapsed := time.Since(startTime).Seconds()
	log.Printf("Upload complete: %s in %.1fs (%.2f MB/s)", filename, elapsed, float64(len(data))/1024/1024/elapsed)

	return time.Now().UnixNano(), nil
}

type uploadProgress struct {
	startTime time.Time
	lastLog   time.Time
	mu        sync.Mutex
}

func (p *uploadProgress) Chunk(_ context.Context, state uploader.ProgressState) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	if now.Sub(p.lastLog) >= 2*time.Second || state.Uploaded == state.Total {
		p.lastLog = now
		elapsed := now.Sub(p.startTime).Seconds()
		speed := float64(state.Uploaded) / 1024 / 1024 / elapsed
		pct := float64(state.Uploaded) / float64(state.Total) * 100
		log.Printf("Upload: %d/%d bytes (%.1f%%) - %.2f MB/s", state.Uploaded, state.Total, pct, speed)
	}
	return nil
}

// ChannelInfo holds channel details
type ChannelInfo struct {
	ID         int64
	AccessHash int64
	Title      string
	Username   string
}

// AppConfig holds the app configuration
type AppConfig struct {
	LastChannelID   int64  `json:"last_channel_id"`
	LastAccessHash  int64  `json:"last_access_hash"`
	LastChannelName string `json:"last_channel_name"`
}

// saveConfig saves the current config to file
func saveConfig(cfg AppConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configFile, data, 0644)
}

// loadConfig loads config from file
func loadConfig() (AppConfig, error) {
	var cfg AppConfig
	data, err := os.ReadFile(configFile)
	if err != nil {
		return cfg, err
	}
	return cfg, json.Unmarshal(data, &cfg)
}

// listAllChannels lists all channels the user has joined
func listAllChannels(ctx context.Context, api *tg.Client) []ChannelInfo {
	log.Println("=== LISTING ALL YOUR CHANNELS ===")

	dialogs, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{
		OffsetPeer: &tg.InputPeerEmpty{},
		Limit:      200,
	})
	if err != nil {
		log.Printf("Error getting dialogs: %v", err)
		return nil
	}

	var channels []ChannelInfo

	switch d := dialogs.(type) {
	case *tg.MessagesDialogs:
		for _, chat := range d.Chats {
			if c, ok := chat.(*tg.Channel); ok {
				channels = append(channels, ChannelInfo{
					ID:         c.ID,
					AccessHash: c.AccessHash,
					Title:      c.Title,
					Username:   c.Username,
				})
			}
		}
	case *tg.MessagesDialogsSlice:
		for _, chat := range d.Chats {
			if c, ok := chat.(*tg.Channel); ok {
				channels = append(channels, ChannelInfo{
					ID:         c.ID,
					AccessHash: c.AccessHash,
					Title:      c.Title,
					Username:   c.Username,
				})
			}
		}
	}

	if len(channels) == 0 {
		log.Println("No channels found")
		return nil
	}

	for i, c := range channels {
		fmt.Printf("[%d] %s", i+1, c.Title)
		if c.Username != "" {
			fmt.Printf(" (@%s)", c.Username)
		}
		fmt.Printf(" (ID: %d)\n", c.ID)
	}

	fmt.Printf("\nTotal channels: %d\n", len(channels))
	log.Println("=== END OF CHANNEL LIST ===")

	return channels
}

// selectChannel interactively asks user to pick a channel
func selectChannel(channels []ChannelInfo) ChannelInfo {
	if len(channels) == 0 {
		return ChannelInfo{}
	}

	if len(channels) == 1 {
		fmt.Printf("\nOnly one channel found: %s\n", channels[0].Title)
		saveConfig(AppConfig{
			LastChannelID:   channels[0].ID,
			LastAccessHash:  channels[0].AccessHash,
			LastChannelName: channels[0].Title,
		})
		return channels[0]
	}

	for {
		fmt.Printf("\nSelect channel (1-%d) [0 to skip]: ", len(channels))
		var input string
		fmt.Scanln(&input)

		var num int
		fmt.Sscanf(input, "%d", &num)

		if num == 0 {
			fmt.Println("Skipping channel selection")
			return ChannelInfo{}
		}

		if num < 1 || num > len(channels) {
			fmt.Printf("Invalid selection. Please enter a number between 1 and %d\n", len(channels))
			continue
		}

		selected := channels[num-1]
		fmt.Printf("Selected: %s (ID: %d)\n", selected.Title, selected.ID)

		saveConfig(AppConfig{
			LastChannelID:   selected.ID,
			LastAccessHash:  selected.AccessHash,
			LastChannelName: selected.Title,
		})

		return selected
	}
}

// syncChannelFiles syncs files from Telegram channel to filesystem
func (tfs *TelegramFS) syncChannelFiles(ctx context.Context) error {
	tfs.mu.Lock()
	defer tfs.mu.Unlock()

	log.Printf("Syncing files from channel %d", tfs.channelID)

	if err := tfs.db.ClearChannel(tfs.channelID); err != nil {
		log.Printf("Warning: failed to clear old channel data: %v", err)
	}

	var allMessages []tg.MessageClass
	offsetID := 0

	for {
		req := &tg.MessagesGetHistoryRequest{
			Peer: &tg.InputPeerChannel{
				ChannelID:  tfs.channelID,
				AccessHash: tfs.accessHash,
			},
			Limit:    100,
			OffsetID: offsetID,
		}

		result, err := tfs.api.MessagesGetHistory(ctx, req)
		if err != nil {
			return fmt.Errorf("failed to get channel history: %w", err)
		}

		messages, ok := result.(*tg.MessagesChannelMessages)
		if !ok {
			return fmt.Errorf("unexpected result type")
		}

		if len(messages.Messages) == 0 {
			break
		}

		allMessages = append(allMessages, messages.Messages...)

		minID := messages.Messages[0].(*tg.Message).ID
		for _, msg := range messages.Messages {
			if m, ok := msg.(*tg.Message); ok && m.ID < minID {
				minID = m.ID
			}
		}
		offsetID = minID

		if len(messages.Messages) < 100 {
			break
		}
	}

	log.Printf("Found %d total messages in channel", len(allMessages))

	filesSynced := 0

	for _, msg := range allMessages {
		message, ok := msg.(*tg.Message)
		if !ok {
			continue
		}

		log.Printf("DEBUG Message %d: Media type=%T, hasMedia=%v", message.ID, message.Media, message.Media != nil)

		var filename string
		var size int64
		var msgID int64
		var fileRef string

		msgID = int64(message.ID)

		switch media := message.Media.(type) {
		case *tg.MessageMediaDocument:
			doc, ok := media.Document.(*tg.Document)
			if !ok {
				continue
			}
			size = int64(doc.Size)
			fileRef = string(doc.FileReference)

			filename = message.Message
			for _, attr := range doc.Attributes {
				if a, ok := attr.(*tg.DocumentAttributeFilename); ok {
					filename = a.FileName
					break
				}
			}

		case *tg.MessageMediaPhoto:
			photo, ok := media.Photo.(*tg.Photo)
			if !ok {
				continue
			}
			var largestSize int64
			for _, s := range photo.Sizes {
				switch ps := s.(type) {
				case *tg.PhotoSize:
					largestSize = int64(ps.Size)
				case *tg.PhotoStrippedSize:
					largestSize = int64(len(ps.Bytes))
				case *tg.PhotoCachedSize:
					largestSize = int64(len(ps.Bytes))
				case *tg.PhotoSizeProgressive:
					if len(ps.Sizes) > 0 {
						largestSize = int64(ps.Sizes[len(ps.Sizes)-1])
					}
				}
			}
			size = largestSize
			fileRef = string(photo.FileReference)

			filename = fmt.Sprintf("photo_%d.jpg", message.ID)
			if message.Message != "" {
				filename = message.Message + ".jpg"
			}

		default:
			continue
		}

		if filename == "" {
			filename = fmt.Sprintf("file_%d", message.ID)
		}

		filename = filepath.Clean(filename)
		filename = filepath.Base(filename)

		existingInode, _, err := tfs.db.GetChild(fuse.FUSE_ROOT_ID, filename)
		if err == nil && existingInode != 0 {
			continue
		}

		newInode, err := tfs.db.GetNextInode()
		if err != nil {
			log.Printf("Error getting next inode: %v", err)
			continue
		}

		if err := tfs.db.CreateInodeForChannel(newInode, fuse.FUSE_ROOT_ID, fuse.S_IFREG|0644, filename, tfs.channelID); err != nil {
			log.Printf("Error creating inode: %v", err)
			continue
		}
		if err := tfs.db.AddChild(fuse.FUSE_ROOT_ID, filename, newInode); err != nil {
			log.Printf("Error adding child: %v", err)
			continue
		}

		if err := tfs.db.UpdateSize(newInode, size); err != nil {
			log.Printf("Error updating size: %v", err)
			continue
		}

		if err := tfs.db.SetTelegramFile(newInode, msgID, fileRef); err != nil {
			log.Printf("Error setting telegram file: %v", err)
			continue
		}

		log.Printf("Synced file: %s (inode: %d, size: %d, msg: %d)", filename, newInode, size, msgID)
		filesSynced++
	}

	log.Printf("Sync completed. Synced %d files from %d messages", filesSynced, len(allMessages))
	return nil
}

// MountTelegramFS mounts the Telegram filesystem
func MountTelegramFS(mountPoint string, tfs *TelegramFS) error {
	opts := &fs.Options{
		MountOptions: fuse.MountOptions{
			FsName:     "telegramfs",
			AllowOther: true,
		},
	}

	server, err := fs.Mount(mountPoint, &RootNode{tfs: tfs}, opts)
	if err != nil {
		return fmt.Errorf("failed to mount: %w", err)
	}

	log.Printf("Mounted TelegramFS at %s", mountPoint)
	log.Printf("Press Ctrl+C to unmount and exit")

	server.Wait()

	return nil
}

func main() {
	mountPoint := os.Getenv("MOUNT_POINT")
	if mountPoint == "" {
		mountPoint = "./telegramfs"
	}

	channelLink := os.Getenv("TELEGRAM_CHANNEL")
	if channelLink == "" {
		channelLink = "jellyfuse"
	}

	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = "telegramfs.db"
	}

	if _, err := os.Stat(mountPoint); os.IsNotExist(err) {
		os.MkdirAll(mountPoint, 0755)
	}

	log.Printf("Iniciando TelegramFUSE...")
	log.Printf("Channel: %s, Mount: %s, DB: %s", channelLink, mountPoint, dbPath)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		sig := <-sigCh
		log.Printf("\nReceived signal %v, shutting down...", sig)
		cancel()

		time.Sleep(500 * time.Millisecond)
		log.Printf("Unmounting %s...", mountPoint)
		exec.Command("fusermount", "-u", mountPoint).Run()
		os.Exit(0)
	}()

	sessionFile := "./telegram_session.dat"
	storage := telegram.FileSessionStorage{Path: sessionFile}

	client := telegram.NewClient(getAPIID(), getEnvRequired("TELEGRAM_API_HASH"), telegram.Options{
		DCList:         dcs.Prod(),
		SessionStorage: &storage,
	})

	authAgent := NewTermAuth()
	flow := auth.NewFlow(authAgent, auth.SendCodeOptions{})

	err := client.Run(ctx, func(ctx context.Context) error {
		log.Println("Iniciando autenticación...")

		if err := client.Auth().IfNecessary(ctx, flow); err != nil {
			log.Printf("Auth error: %v", err)
			return fmt.Errorf("error en autenticación: %w", err)
		}

		log.Println("Autenticación exitosa!")
		log.Println("Sesión guardada en:", sessionFile)

		api := client.API()

		fmt.Println("\n=== AVAILABLE CHANNELS ===")
		channels := listAllChannels(ctx, api)

		var selectedChannel ChannelInfo

		cfg, err := loadConfig()
		if err == nil && cfg.LastChannelID != 0 {
			for _, ch := range channels {
				if ch.ID == cfg.LastChannelID {
					fmt.Printf("\nUsing saved channel: %s (ID: %d)\n", cfg.LastChannelName, cfg.LastChannelID)
					selectedChannel = ChannelInfo{
						ID:         cfg.LastChannelID,
						AccessHash: cfg.LastAccessHash,
						Title:      cfg.LastChannelName,
					}
					break
				}
			}
		}

		// Only prompt if interactive
		if selectedChannel.ID == 0 && len(channels) > 0 {
			if isInteractive {
				selectedChannel = selectChannel(channels)
			} else {
				// Non-interactive: use first available channel
				selectedChannel = channels[0]
				fmt.Printf("Non-interactive mode, using first channel: %s\n", selectedChannel.Title)
			}
		} else if selectedChannel.ID == 0 {
			log.Println("No channels available")
		}

		channelID := selectedChannel.ID
		accessHash := selectedChannel.AccessHash

		if channelID != 0 {
			log.Printf("Using channel: %s (ID: %d)", selectedChannel.Title, channelID)
		}

		tfs, err := NewTelegramFS(dbPath, client, api, channelID, accessHash)
		if err != nil {
			return fmt.Errorf("failed to create filesystem: %w", err)
		}

		if channelID != 0 {
			if err := tfs.syncChannelFiles(ctx); err != nil {
				log.Printf("Warning: sync failed: %v", err)
			}
		}

		return MountTelegramFS(mountPoint, tfs)
	})

	if err != nil {
		log.Fatalf("Error: %v", err)
	}
}
