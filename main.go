package main

import (
	"bytes"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	nsWSDL = "http://schemas.xmlsoap.org/wsdl/"
	nsXSD  = "http://www.w3.org/2001/XMLSchema"
)

type (
	// wsdl:import
	wsdlImport struct {
		Location string `xml:"location,attr"`
	}
	// xsd:import
	xsdImport struct {
		SchemaLocation string `xml:"schemaLocation,attr"`
		Namespace     string `xml:"namespace,attr"`
	}
	// xsd:include
	xsdInclude struct {
		SchemaLocation string `xml:"schemaLocation,attr"`
	}
)

// rawXML для извлечения импортов без полного парсинга всех неймспейсов
type rawXML struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Content []byte     `xml:",innerxml"`
}

func main() {
	urlArg := flag.String("url", "", "URL WSDL для загрузки (обязательно)")
	outArg := flag.String("out", "", "Папка для сохранения (по умолчанию wsdl, wsdl2, ...)")
	flag.Parse()

	if *urlArg == "" {
		fmt.Fprintln(os.Stderr, "Укажите -url с адресом WSDL")
		flag.Usage()
		os.Exit(1)
	}

	outDir := *outArg
	if outDir == "" {
		outDir = nextOutputDir("wsdl")
	}

	if err := os.MkdirAll(outDir, 0755); err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка создания папки %s: %v\n", outDir, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "Сохранение в: %s\n", outDir)

	baseURL, err := url.Parse(*urlArg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Некорректный URL: %v\n", err)
		os.Exit(1)
	}

	downloaded := make(map[string]string) // URL -> локальный путь
	if err := downloadRecursive(baseURL, *urlArg, outDir, baseURL, downloaded); err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "Готово. Загружено файлов: %d\n", len(downloaded))
}

func nextOutputDir(prefix string) string {
	dir := prefix
	for i := 1; ; i++ {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return dir
		}
		dir = fmt.Sprintf("%s%d", prefix, i)
	}
}

func downloadRecursive(baseURL *url.URL, fetchURL, outDir string, resolveBase *url.URL, downloaded map[string]string) error {
	norm := normalizeURL(fetchURL)
	if _, ok := downloaded[norm]; ok {
		return nil // уже скачан
	}

	body, err := fetch(fetchURL)
	if err != nil {
		return fmt.Errorf("загрузка %s: %w", fetchURL, err)
	}

	baseName := fileBaseName(fetchURL)
	ext := filepath.Ext(baseName)
	if ext == "" {
		ext = ".xml"
	}
	localPath := filepath.Join(outDir, baseName)
	if _, err := os.Stat(localPath); err == nil {
		// имя занято — делаем уникальное
		localPath = uniquePath(outDir, baseName)
	}

	toWrite := body
	if formatted, err := formatXML(body); err == nil {
		toWrite = formatted
	}
	if err := os.WriteFile(localPath, toWrite, 0644); err != nil {
		return fmt.Errorf("запись %s: %w", localPath, err)
	}
	downloaded[norm] = localPath

	imports, err := extractImports(body, resolveBase)
	if err != nil {
		return fmt.Errorf("разбор импортов из %s: %w", fetchURL, err)
	}

	for _, imp := range imports {
		if imp == "" || imp == norm {
			continue
		}
		if err := downloadRecursive(baseURL, imp, outDir, resolveURL(resolveBase, imp), downloaded); err != nil {
			return err
		}
	}

	return nil
}

func fetch(u string) ([]byte, error) {
	resp, err := http.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func normalizeURL(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return u
	}
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/")
}

func resolveURL(base *url.URL, ref string) *url.URL {
	if base == nil {
		b, _ := url.Parse(ref)
		return b
	}
	r, err := base.Parse(ref)
	if err != nil {
		return base
	}
	return r
}

func fileBaseName(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return "document.xml"
	}
	q := parsed.Query()
	if xsd := q.Get("xsd"); xsd != "" {
		return xsd + ".xsd"
	}
	if wsdl := q.Get("wsdl"); wsdl != "" {
		return "service.wsdl"
	}
	path := parsed.Path
	if path == "" || strings.HasSuffix(path, "/") {
		return "document.xml"
	}
	name := filepath.Base(path)
	if name == "" || name == "." {
		return "document.xml"
	}
	if filepath.Ext(name) == "" {
		return name + ".xml"
	}
	return name
}

func uniquePath(dir, baseName string) string {
	base := strings.TrimSuffix(baseName, filepath.Ext(baseName))
	ext := filepath.Ext(baseName)
	for i := 1; ; i++ {
		candidate := filepath.Join(dir, base+fmt.Sprintf("_%d", i)+ext)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

// formatXML переформатирует XML с отступами (4 пробела) и UTF-8.
// При ошибке парсинга возвращает исходные байты без изменений через err != nil.
func formatXML(body []byte) ([]byte, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Entity = xml.HTMLEntity
	var buf bytes.Buffer
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "    ")
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if err := enc.EncodeToken(tok); err != nil {
			return nil, err
		}
	}
	if err := enc.Flush(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func extractImports(body []byte, base *url.URL) ([]string, error) {
	var urls []string
	dec := xml.NewDecoder(strings.NewReader(string(body)))
	dec.Entity = xml.HTMLEntity

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}

		local := start.Name.Local
		space := start.Name.Space

		var schemaLocation string
		switch {
		case (space == nsWSDL || space == "") && local == "import":
			for _, a := range start.Attr {
				if a.Name.Local == "location" {
					schemaLocation = a.Value
					break
				}
			}
		case (space == nsXSD || space == "") && (local == "import" || local == "include"):
			for _, a := range start.Attr {
				if a.Name.Local == "schemaLocation" {
					schemaLocation = a.Value
					break
				}
			}
		}

		if schemaLocation != "" {
			resolved := resolveURL(base, schemaLocation).String()
			urls = append(urls, resolved)
		}
	}

	return urls, nil
}
