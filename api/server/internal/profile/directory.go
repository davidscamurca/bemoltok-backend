package profile

import (
	"bufio"
	"context"
	"log"
	"os"
	"strings"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
)

// LoadDirectory reads the hashed artifact (email_hmac;id_cliente) into a map.
// A missing file is not fatal: the service runs without auto-link (users fall
// back to manual ID_CLIENTE entry).
func LoadDirectory(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	dir := make(map[string]string)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		i := strings.IndexByte(line, ';')
		if i <= 0 || i == len(line)-1 {
			continue
		}
		h := strings.TrimSpace(line[:i])
		id := strings.TrimSpace(line[i+1:])
		if h != "" && id != "" {
			dir[h] = id
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return dir, nil
}

// TryAutoLink resolves a user's email against the directory and, when found AND
// the ID_CLIENTE exists in the recommendation index, links it to the user with
// verified=true. Returns (nil, false) on miss so caller keeps manual fallback.
func TryAutoLink(
	ctx context.Context,
	accounts *AccountStore,
	indexStore *catalog.IndexStore,
	directory map[string]string,
	hmacSecret, uid, email string,
) (*UserProfile, bool) {
	if len(directory) == 0 || hmacSecret == "" || email == "" || accounts == nil {
		return nil, false
	}
	id, ok := directory[auth.HmacEmail(hmacSecret, email)]
	if !ok {
		return nil, false
	}
	idx := indexStore.Get()
	if idx == nil {
		return nil, false
	}
	if _, inIndex := idx.ClientMap[id]; !inIndex {
		log.Printf("auto-link skipped: directory id %q not in recommendation index", id)
		return nil, false
	}
	prof, err := accounts.SetClientID(ctx, uid, id, true)
	if err != nil {
		log.Printf("auto-link setClientID failed: %v", err)
		return nil, false
	}
	return prof, true
}
