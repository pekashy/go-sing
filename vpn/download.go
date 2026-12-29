package vpn

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"go-sing/config"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	licenseName = "sing-box-license"
	archiveName = "sing-box.zip"
	// newSingBoxName must end in .exe, or Windows will not run the file to try it out.
	newSingBoxName = "sing-box.new.exe"
	maxSingBoxSize = 1 << 30
)

var (
	stallTimeout    = 60 * time.Second
	maxDownloadSize = int64(1 << 30)
)

// errUnusable marks an archive that arrived whole and does not hold a sing-box that runs.
type errUnusable struct{ cause error }

func (e errUnusable) Error() string { return e.cause.Error() }

var errNotInArchive = errors.New("not found in the archive")

func (c *Controller) download(delivery *config.DeliveryConfig) (*build, error) {
	if err := os.MkdirAll(c.dataDir, 0755); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}

	c.sayOnce("Starting sing-box download...")

	c.sayOnce("Downloading license file...")
	if err := c.downloadFile(delivery.SingBoxLicenseFile, filepath.Join(c.dataDir, licenseName)); err != nil {
		return nil, fmt.Errorf("downloading license: %w", err)
	}

	c.sayOnce("Downloading sing-box.zip...")
	archive := filepath.Join(c.dataDir, archiveName)
	defer os.Remove(archive)
	if err := c.downloadFile(delivery.SingBoxZipURL, archive); err != nil {
		return nil, fmt.Errorf("downloading zip: %w", err)
	}

	c.sayOnce("Extracting sing-box.zip...")
	downloaded := &build{path: filepath.Join(c.dataDir, newSingBoxName), version: delivery.SingBoxVersion}
	if err := extractFile(archive, delivery.InArchiveExecPath, downloaded.path); err != nil {
		os.Remove(downloaded.path)
		err = fmt.Errorf("extracting zip: %w", err)
		if errors.Is(err, errNotInArchive) {
			return nil, errUnusable{err}
		}
		return nil, err
	}
	if err := c.tryOut(downloaded.path); err != nil {
		os.Remove(downloaded.path)
		return nil, errUnusable{fmt.Errorf("trying out the downloaded %s: %w", config.SingBoxExeName, err)}
	}
	return downloaded, nil
}

type progressReader struct {
	source  io.Reader
	stalled *time.Timer
}

func (p *progressReader) Read(buffer []byte) (int, error) {
	n, err := p.source.Read(buffer)
	if n > 0 {
		p.stalled.Reset(stallTimeout)
	}
	return n, err
}

// downloadFile gives the file its name only when all of it has arrived.
func (c *Controller) downloadFile(url, path string) error {
	if url == "" {
		return errors.New("the delivery config names no address for it")
	}
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	stalled := time.AfterFunc(stallTimeout, cancel)
	defer stalled.Stop()

	err := c.downloadTo(ctx, url, path+".tmp", stalled)
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		os.Remove(path + ".tmp")
		if ctx.Err() != nil && c.ctx.Err() == nil {
			return fmt.Errorf("the server sent nothing for %v", stallTimeout)
		}
	}
	return err
}

func (c *Controller) downloadTo(ctx context.Context, url, path string, stalled *time.Timer) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, resp.Status)
	}

	file, err := os.Create(path)
	if err != nil {
		return err
	}
	written, err := io.Copy(file, io.LimitReader(&progressReader{source: resp.Body, stalled: stalled}, maxDownloadSize+1))
	if err == nil && written > maxDownloadSize {
		err = fmt.Errorf("the server sent more than %d MB", maxDownloadSize>>20)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

func extractFile(archive, name, target string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer reader.Close()

	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		source, err := file.Open()
		if err != nil {
			return err
		}
		defer source.Close()

		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(source, maxSingBoxSize))
		if err == nil {
			err = out.Sync()
		}
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		return err
	}
	return fmt.Errorf("%s %w", name, errNotInArchive)
}
