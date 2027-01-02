package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	maxCommonsBytes    = 4 << 20
	maxReferenceBytes  = 16 << 20
	maxReferenceAuthor = 120
	maxReferenceDate   = 40
	maxReferenceSlug   = 40
)

var commonsAPIURL = "https://commons.wikimedia.org/w/api.php"
var referenceTagRE = regexp.MustCompile(`<[^>]*>`)

// Credit describes one downloaded reference and its provenance.
type Credit struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	FilePage string `json:"file_page"`
	Author   string `json:"author"`
	Licence  string `json:"licence"`
	Date     string `json:"date"`
	File     string `json:"file"`
}

type referenceStoryboardScene struct {
	People  []string `json:"people"`
	Objects []string `json:"objects"`
}

type commonsMetadataValue struct {
	Value string `json:"value"`
}

type commonsExtMetadata struct {
	LicenseShortName commonsMetadataValue `json:"LicenseShortName"`
	Artist           commonsMetadataValue `json:"Artist"`
	DateTimeOriginal commonsMetadataValue `json:"DateTimeOriginal"`
}

type commonsImageInfo struct {
	URL            string             `json:"url"`
	ThumbURL       string             `json:"thumburl"`
	DescriptionURL string             `json:"descriptionurl"`
	ExtMetadata    commonsExtMetadata `json:"extmetadata"`
}

type commonsPage struct {
	Title     string             `json:"title"`
	ImageInfo []commonsImageInfo `json:"imageinfo"`
}

// referenceNames returns each non-empty name once, in storyboard order.
func referenceNames(e *Episode) ([]string, error) {
	if e == nil {
		return nil, fmt.Errorf("references: episode is nil")
	}
	data, err := os.ReadFile(e.Path("storyboard.json"))
	if err != nil {
		return nil, fmt.Errorf("references: read storyboard.json: %w", err)
	}
	var scenes map[string]referenceStoryboardScene
	if err := json.Unmarshal(data, &scenes); err != nil {
		return nil, fmt.Errorf("references: decode storyboard.json: %w", err)
	}

	ids := make([]string, 0, len(scenes))
	for id := range scenes {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	names := make([]string, 0)
	seen := make(map[string]struct{})
	for _, id := range ids {
		scene := scenes[id]
		for _, name := range append(append([]string(nil), scene.People...), scene.Objects...) {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}
	return names, nil
}

// referenceSlug makes a safe, bounded filename key from a storyboard name.
func referenceSlug(name string) string {
	var b strings.Builder
	pendingDash := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if pendingDash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			pendingDash = false
		} else if b.Len() > 0 {
			pendingDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > maxReferenceSlug {
		slug = strings.TrimRight(slug[:maxReferenceSlug], "-")
	}
	if slug == "" {
		return "reference"
	}
	return slug
}

// referenceMetadataText removes markup, unescapes entities, and bounds text.
func referenceMetadataText(value string, limit int) string {
	text := referenceTagRE.ReplaceAllString(value, "")
	text = strings.Join(strings.Fields(html.UnescapeString(text)), " ")
	runes := []rune(text)
	if len(runes) > limit {
		text = string(runes[:limit])
	}
	return text
}

func acceptableReferenceLicence(licence string) bool {
	switch strings.ToLower(strings.TrimSpace(licence)) {
	case "public domain", "cc0", "cc0 1.0", "pd":
		return true
	default:
		return false
	}
}

// searchCommonsHTTP performs one Commons file-namespace search.
func searchCommonsHTTP(ctx context.Context, name string) ([]commonsPage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, commonsAPIURL, nil)
	if err != nil {
		return nil, fmt.Errorf("references: create Commons request: %w", err)
	}
	query := req.URL.Query()
	query.Set("action", "query")
	query.Set("format", "json")
	query.Set("generator", "search")
	query.Set("gsrnamespace", "6")
	query.Set("gsrsearch", name)
	query.Set("gsrlimit", "10")
	query.Set("prop", "imageinfo")
	query.Set("iiprop", "url|extmetadata")
	query.Set("iiurlwidth", "1024")
	req.URL.RawQuery = query.Encode()
	req.Header.Set("User-Agent", userAgent)

	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("references: Commons search: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("references: Commons returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Query struct {
			Pages map[string]commonsPage `json:"pages"`
		} `json:"query"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxCommonsBytes)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("references: decode Commons response: %w", err)
	}
	ids := make([]string, 0, len(payload.Query.Pages))
	for id := range payload.Query.Pages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	pages := make([]commonsPage, 0, len(ids))
	for _, id := range ids {
		pages = append(pages, payload.Query.Pages[id])
	}
	return pages, nil
}

// downloadReferenceHTTP saves an image below the episode without a partial file.
func downloadReferenceHTTP(ctx context.Context, rawURL, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("references: create image request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("references: download image: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("references: image returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReferenceBytes+1))
	if err != nil {
		return fmt.Errorf("references: read image: %w", err)
	}
	if len(body) > maxReferenceBytes {
		return fmt.Errorf("references: image exceeds %d bytes", maxReferenceBytes)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("references: create refs directory: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return fmt.Errorf("references: write image: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("references: replace image: %w", err)
	}
	return nil
}

func writeCredits(e *Episode, credits []Credit) error {
	data, err := json.MarshalIndent(credits, "", "  ")
	if err != nil {
		return fmt.Errorf("references: encode credits.json: %w", err)
	}
	tmp := e.Path("credits.json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("references: write credits.json: %w", err)
	}
	if err := os.Rename(tmp, e.Path("credits.json")); err != nil {
		return fmt.Errorf("references: replace credits.json: %w", err)
	}
	return nil
}

func runReferences(ctx context.Context, e *Episode) error {
	names, err := referenceNames(e)
	if err != nil {
		return err
	}
	credits := make([]Credit, 0)
	for _, name := range names {
		pages, err := searchCommonsHTTP(ctx, name)
		if err != nil {
			return fmt.Errorf("references: search %q: %w", name, err)
		}

		var credit *Credit
		for _, page := range pages {
			if len(page.ImageInfo) == 0 {
				continue
			}
			info := page.ImageInfo[0]
			licence := info.ExtMetadata.LicenseShortName.Value
			if !acceptableReferenceLicence(licence) {
				continue
			}
			rawURL := info.ThumbURL
			if rawURL == "" {
				rawURL = info.URL
			}
			if rawURL == "" {
				continue
			}

			key := referenceSlug(name)
			file := filepath.Join("refs", key+".jpg")
			if err := downloadReferenceHTTP(ctx, rawURL, e.Path("refs", key+".jpg")); err != nil {
				log.Printf("references: could not download %q — continuing without a reference: %v", name, err)
				break
			}
			credit = &Credit{
				Key:      key,
				Title:    page.Title,
				FilePage: info.DescriptionURL,
				Author:   referenceMetadataText(info.ExtMetadata.Artist.Value, maxReferenceAuthor),
				Licence:  licence,
				Date:     referenceMetadataText(info.ExtMetadata.DateTimeOriginal.Value, maxReferenceDate),
				File:     file,
			}
			break
		}
		if credit == nil {
			log.Printf("references: no acceptable file for %q — continuing without a reference", name)
			continue
		}
		credits = append(credits, *credit)
	}
	return writeCredits(e, credits)
}

func hasReferences(e *Episode) bool {
	if e == nil {
		return false
	}
	data, err := os.ReadFile(e.Path("credits.json"))
	if err != nil {
		return false
	}
	var credits []Credit
	if err := json.Unmarshal(data, &credits); err != nil || credits == nil {
		return false
	}
	return true
}

func cleanReferences(e *Episode) {
	if e == nil {
		return
	}
	_ = os.Remove(e.Path("credits.json"))
	_ = os.RemoveAll(e.Path("refs"))
}

func init() {
	registerStage("references", runReferences, hasReferences, cleanReferences)
}
