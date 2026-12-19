package reviewtools

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	GoBuildCacheCommand = "__go-build-cache"
	goBuildCacheSeed    = "REVIEWHATCH_GO_BUILD_CACHE_SEED"
	goCacheReadme       = "This directory holds cached build artifacts from the Go build system.\n"
)

func sandboxGoBuildCache(caches goCaches, home, storage, scratch string) (env, readable []string, err error) {
	local := filepath.Join(scratch, "go-build")
	if caches.project != "" {
		local = filepath.Join(caches.project, "go-build")
		if err := os.MkdirAll(local, 0700); err != nil {
			return nil, nil, toolSetupError("Could not create the project Go build cache.")
		}
		if caches.trimpath {
			// Without -trimpath, compile action IDs embed each snapshot's
			// directory and never hit. The seed is keyed without it.
			return []string{"GOCACHE=" + local, "GOFLAGS=-trimpath"}, nil, nil
		}
	}
	seed, readable, err := seedGoBuildCache(caches.build, home, storage)
	if err != nil {
		return nil, nil, err
	}
	if seed == nil {
		if caches.project != "" {
			return []string{"GOCACHE=" + local}, nil, nil
		}
		return nil, nil, nil
	}
	if caches.project == "" {
		if err := os.Mkdir(local, 0700); err != nil {
			return nil, nil, toolSetupError("Could not create the private Go build cache.")
		}
	}
	return append([]string{"GOCACHE=" + local}, seed...), readable, nil
}

// seedGoBuildCache returns the GOCACHEPROG settings that read a trusted
// operator cache, or nil when none is usable.
func seedGoBuildCache(configured, home, storage string) (env, readable []string, err error) {
	if configured == "" {
		return nil, nil, nil
	}
	seed, err := filepath.EvalSymlinks(configured)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil || unsafeRuntime(configured, seed, home, storage) {
		return nil, nil, toolSetupError("goBuildCache must name a specific trusted Go build cache.")
	}
	root, err := os.OpenRoot(seed)
	if err != nil {
		return nil, nil, toolSetupError("Could not open the configured Go build cache.")
	}
	defer func() { _ = root.Close() }()
	marker, err := readCacheRecord(root, "README", len(goCacheReadme))
	if err != nil || string(marker) != goCacheReadme {
		return nil, nil, nil
	}

	helper, err := os.Executable()
	if err == nil {
		helper, err = filepath.EvalSymlinks(helper)
	}
	if err != nil {
		return nil, nil, toolSetupError("Could not locate the ReviewRabbit Go cache helper.")
	}
	quote := "'"
	if strings.Contains(helper, quote) {
		quote = "\""
		if strings.Contains(helper, quote) {
			return nil, nil, toolSetupError("The ReviewRabbit executable path cannot be quoted for Go.")
		}
	}
	return []string{
		"GOCACHEPROG=" + quote + helper + quote + " " + GoBuildCacheCommand,
		goBuildCacheSeed + "=" + seed,
	}, []string{seed, helper}, nil
}

type cacheRequest struct {
	ID       int64
	Command  string
	ActionID []byte
	OutputID []byte
	BodySize int64
}

type cacheResponse struct {
	ID            int64
	KnownCommands []string   `json:",omitempty"`
	Miss          bool       `json:",omitempty"`
	OutputID      []byte     `json:",omitempty"`
	Size          int64      `json:",omitempty"`
	DiskPath      string     `json:",omitempty"`
	Time          *time.Time `json:",omitempty"`
}

// RunGoBuildCache serves Go's GOCACHEPROG protocol inside the lint sandbox.
func RunGoBuildCache(input io.Reader, output io.Writer) error {
	local, err := os.OpenRoot(os.Getenv("GOCACHE"))
	if err != nil {
		return err
	}
	defer func() { _ = local.Close() }()
	seed, err := os.OpenRoot(os.Getenv(goBuildCacheSeed))
	if err == nil {
		defer func() { _ = seed.Close() }()
	}
	decoder := bufio.NewReaderSize(input, 4096)
	encoder := json.NewEncoder(output)
	if err := encoder.Encode(cacheResponse{KnownCommands: []string{"get", "put", "close"}}); err != nil {
		return err
	}
	for {
		line, err := decoder.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var request cacheRequest
		if err := json.Unmarshal(line, &request); err != nil {
			return err
		}
		response := cacheResponse{ID: request.ID}
		if request.Command == "close" {
			return encoder.Encode(response)
		}
		if len(request.ActionID) != sha256.Size {
			return errors.New("invalid Go cache action ID")
		}
		action := hex.EncodeToString(request.ActionID)
		switch request.Command {
		case "get":
			if !findGoCacheEntry(local, action, &response) {
				response.Miss = !findGoCacheEntry(seed, action, &response)
			}
		case "put":
			path, err := writeGoCacheEntry(local, action, request, decoder)
			if err != nil {
				return err
			}
			response.DiskPath = path
		default:
			return errors.New("unsupported Go cache command")
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
}

func cacheFilename(id, suffix string) string {
	return id[:2] + "/" + id + suffix
}

func readCacheRecord(root *os.Root, path string, limit int) ([]byte, error) {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("invalid Go cache record")
	}
	return io.ReadAll(io.LimitReader(f, int64(limit)))
}

func findGoCacheEntry(root *os.Root, action string, response *cacheResponse) bool {
	if root == nil {
		return false
	}
	const recordSize = 175
	raw, err := readCacheRecord(root, cacheFilename(action, "-a"), recordSize+1)
	if err != nil || len(raw) != recordSize {
		return false
	}
	fields := strings.Fields(string(raw))
	if len(fields) != 5 || fields[0] != "v1" || fields[1] != action {
		return false
	}
	output, idErr := hex.DecodeString(fields[2])
	size, sizeErr := strconv.ParseInt(fields[3], 10, 64)
	stamp, timeErr := strconv.ParseInt(fields[4], 10, 64)
	if idErr != nil || len(output) != sha256.Size || sizeErr != nil || size < 0 || timeErr != nil {
		return false
	}
	path := cacheFilename(fields[2], "-d")
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return false
	}
	response.DiskPath, response.OutputID, response.Size = filepath.Join(root.Name(), path), output, size
	response.Time = new(time.Unix(0, stamp))
	return true
}

func writeGoCacheEntry(root *os.Root, action string, request cacheRequest, input *bufio.Reader) (string, error) {
	if len(request.OutputID) != sha256.Size || request.BodySize < 0 || request.BodySize > math.MaxInt64/2 {
		return "", errors.New("invalid Go cache output")
	}
	if request.BodySize == 0 {
		empty := sha256.Sum256(nil)
		if !bytes.Equal(empty[:], request.OutputID) {
			return "", errors.New("invalid empty Go cache body")
		}
	}
	id := hex.EncodeToString(request.OutputID)
	body := cacheFilename(id, "-d")
	if err := root.MkdirAll(id[:2], 0700); err != nil {
		return "", err
	}
	if err := writeCacheFile(root, body, func(w io.Writer) error {
		if request.BodySize == 0 {
			return nil
		}
		if err := readCacheQuote(input); err != nil {
			return err
		}
		encoded := (request.BodySize + 2) / 3 * 4
		hash := sha256.New()
		decoded := base64.NewDecoder(base64.StdEncoding, io.LimitReader(input, encoded))
		size, err := io.Copy(io.MultiWriter(w, hash), decoded)
		if err != nil || size != request.BodySize || !bytes.Equal(hash.Sum(nil), request.OutputID) {
			return errors.New("invalid Go cache body")
		}
		return readCacheQuote(input)
	}); err != nil {
		return "", err
	}
	if err := root.MkdirAll(action[:2], 0700); err != nil {
		return "", err
	}
	err := writeCacheFile(root, cacheFilename(action, "-a"), func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "v1 %s %s %20d %20d\n", action, id, request.BodySize, time.Now().UnixNano())
		return err
	})
	return filepath.Join(root.Name(), body), err
}

func readCacheQuote(input *bufio.Reader) error {
	for {
		b, err := input.ReadByte()
		if err != nil {
			return err
		}
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		case '"':
			return nil
		default:
			return errors.New("invalid Go cache body delimiter")
		}
	}
}

func writeCacheFile(root *os.Root, name string, write func(io.Writer) error) error {
	file, err := os.CreateTemp(root.Name(), ".writing-*")
	if err != nil {
		return err
	}
	temp := filepath.Base(file.Name())
	defer func() { _ = root.Remove(temp) }()
	if err := errors.Join(write(file), file.Close()); err != nil {
		return err
	}
	return root.Rename(temp, name)
}
