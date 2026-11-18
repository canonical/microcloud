package lxd

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"

	lxdclient "github.com/canonical/lxd/client"
	"github.com/canonical/lxd/shared/api"
	"github.com/canonical/lxd/shared/revert"
	"gopkg.in/yaml.v3"
)

// metadataYAMLName is the well-known name of an image's metadata file.
const metadataYAMLName = "metadata.yaml"

// ConnectImageServer connects to a public, unauthenticated image remote.
func ConnectImageServer(name string) (lxdclient.ImageServer, error) {
	configDir, err := lxcConfigDir()
	if err != nil {
		return nil, err
	}

	conf, err := loadLXCConfig(configDir)
	if err != nil {
		return nil, err
	}

	s, err := conf.GetImageServer(name)
	if err != nil {
		return nil, fmt.Errorf("Cannot connect to remote %q: %w", name, err)
	}

	return s, nil
}

// ListImages returns every image in conn's project.
func ListImages(conn *Connection) ([]api.Image, error) {
	images, err := conn.Server().GetImages()
	if err != nil {
		return nil, fmt.Errorf("Cannot list images in project %q: %w", conn.Project(), err)
	}

	return images, nil
}

// CopyImageFromRemote copies image from remote into conn's project, waiting for completion, and
// returns its fingerprint.
func CopyImageFromRemote(conn *Connection, remote lxdclient.ImageServer, image api.Image) (string, error) {
	op, err := conn.Server().CopyImage(remote, image, &lxdclient.ImageCopyArgs{})
	if err != nil {
		return "", fmt.Errorf("Cannot copy image %q into project %q: %w", image.Fingerprint, conn.Project(), err)
	}

	err = op.Wait()
	if err != nil {
		return "", fmt.Errorf("Cannot copy image %q into project %q: %w", image.Fingerprint, conn.Project(), err)
	}

	return image.Fingerprint, nil
}

// DeleteImage deletes the image with the given fingerprint on conn.
func DeleteImage(conn *Connection, fingerprint string) error {
	op, err := conn.Server().DeleteImage(fingerprint)
	if err == nil {
		err = op.Wait()
	}

	if err != nil && !api.StatusErrorCheck(err, 404) {
		return fmt.Errorf("Cannot delete image %q: %w", fingerprint, err)
	}

	return nil
}

// RandomImageAlias returns a random image alias prefixed with prefix.
func RandomImageAlias(prefix string) string {
	return fmt.Sprintf("%s%06d", prefix, rand.Intn(1_000_000))
}

// PickExistingImage returns an arbitrary image already present in conn's project. It fails with an
// error if the project has no images at all.
func PickExistingImage(conn *Connection) (api.Image, error) {
	images, err := ListImages(conn)
	if err != nil {
		return api.Image{}, err
	}

	if len(images) == 0 {
		return api.Image{}, fmt.Errorf("Cannot pick an existing image: Project %q has no images", conn.Project())
	}

	return images[0], nil
}

// ExportImage downloads fingerprint's metadata (and, if present, its separate rootfs) tarball(s)
// from conn into destDir, returning their paths. rootfsPath is "" if the image only has a single,
// combined tarball (no separate rootfs file).
func ExportImage(conn *Connection, fingerprint, destDir string) (metadataPath, rootfsPath string, err error) {
	metadataPath = filepath.Join(destDir, fingerprint)
	rootfsPath = metadataPath + ".root"

	metaFile, err := os.Create(metadataPath)
	if err != nil {
		return "", "", fmt.Errorf("Cannot create export destination %q: %w", metadataPath, err)
	}

	defer func() { _ = metaFile.Close() }()

	rootfsFile, err := os.Create(rootfsPath)
	if err != nil {
		return "", "", fmt.Errorf("Cannot create export destination %q: %w", rootfsPath, err)
	}

	defer func() { _ = rootfsFile.Close() }()

	resp, err := conn.Server().GetImageFile(fingerprint, lxdclient.ImageFileRequest{
		MetaFile:   metaFile,
		RootfsFile: rootfsFile,
	})
	if err != nil {
		return "", "", fmt.Errorf("Cannot export image %q: %w", fingerprint, err)
	}

	err = metaFile.Truncate(resp.MetaSize)
	if err != nil {
		return "", "", fmt.Errorf("Cannot truncate exported metadata file %q: %w", metadataPath, err)
	}

	if resp.RootfsSize == 0 {
		// No separate rootfs file was returned (single combined tarball): drop the empty
		// placeholder created above.
		err = rootfsFile.Close()
		if err != nil {
			return "", "", fmt.Errorf("Cannot close empty rootfs placeholder %q: %w", rootfsPath, err)
		}

		err = os.Remove(rootfsPath)
		if err != nil {
			return "", "", fmt.Errorf("Cannot remove empty rootfs placeholder %q: %w", rootfsPath, err)
		}

		return metadataPath, "", nil
	}

	err = rootfsFile.Truncate(resp.RootfsSize)
	if err != nil {
		return "", "", fmt.Errorf("Cannot truncate exported rootfs file %q: %w", rootfsPath, err)
	}

	return metadataPath, rootfsPath, nil
}

// AddImageMetadataProperty unpacks the metadata tarball at metadataPath, sets key=value on its
// "properties" (alongside whatever templates/ directory it carries, preserved as-is), repacks it
// into a new tarball alongside the original (metadataPath + ".repacked"), and returns the new
// tarball's path.
func AddImageMetadataProperty(metadataPath, key, value string) (newMetadataPath string, err error) {
	unpackDir, err := os.MkdirTemp(filepath.Dir(metadataPath), "metadata-unpack-")
	if err != nil {
		return "", fmt.Errorf("Cannot create temp dir to unpack %q: %w", metadataPath, err)
	}

	defer func() { _ = os.RemoveAll(unpackDir) }()

	err = untarAll(metadataPath, unpackDir)
	if err != nil {
		return "", fmt.Errorf("Cannot unpack metadata tarball %q: %w", metadataPath, err)
	}

	yamlPath := filepath.Join(unpackDir, metadataYAMLName)

	raw, err := os.ReadFile(yamlPath)
	if err != nil {
		return "", fmt.Errorf("Cannot read %q from unpacked metadata tarball: %w", metadataYAMLName, err)
	}

	var meta api.ImageMetadata

	err = yaml.Unmarshal(raw, &meta)
	if err != nil {
		return "", fmt.Errorf("Cannot parse %q: %w", metadataYAMLName, err)
	}

	if meta.Properties == nil {
		meta.Properties = map[string]string{}
	}

	meta.Properties[key] = value

	out, err := yaml.Marshal(meta)
	if err != nil {
		return "", fmt.Errorf("Cannot re-marshal %q: %w", metadataYAMLName, err)
	}

	err = os.WriteFile(yamlPath, out, 0o644)
	if err != nil {
		return "", fmt.Errorf("Cannot write updated %q: %w", metadataYAMLName, err)
	}

	newMetadataPath = metadataPath + ".repacked"

	err = tarDir(unpackDir, newMetadataPath)
	if err != nil {
		return "", fmt.Errorf("Cannot repack metadata tarball to %q: %w", newMetadataPath, err)
	}

	return newMetadataPath, nil
}

// ImportImage uploads metadataPath (and, if set, the separate rootfsPath) into conn's project as
// a new image under alias, returning its fingerprint.
func ImportImage(conn *Connection, metadataPath, rootfsPath, alias string) (fingerprint string, err error) {
	metaFile, err := os.Open(metadataPath)
	if err != nil {
		return "", fmt.Errorf("Cannot open metadata tarball %q: %w", metadataPath, err)
	}

	defer func() { _ = metaFile.Close() }()

	createArgs := &lxdclient.ImageCreateArgs{
		MetaFile: metaFile,
		MetaName: filepath.Base(metadataPath),
	}

	if rootfsPath != "" {
		rootfsFile, err := os.Open(rootfsPath)
		if err != nil {
			return "", fmt.Errorf("Cannot open rootfs file %q: %w", rootfsPath, err)
		}

		defer func() { _ = rootfsFile.Close() }()

		createArgs.RootfsFile = rootfsFile
		createArgs.RootfsName = filepath.Base(rootfsPath)
	}

	req := api.ImagesPost{
		Filename: createArgs.MetaName,
	}

	op, err := conn.Server().CreateImage(req, createArgs)
	if err != nil {
		return "", fmt.Errorf("Cannot import image under alias %q: %w", alias, err)
	}

	err = op.Wait()
	if err != nil {
		return "", fmt.Errorf("Cannot import image under alias %q: %w", alias, err)
	}

	opAPI := op.Get()

	fp, ok := opAPI.Metadata["fingerprint"].(string)
	if !ok {
		return "", fmt.Errorf(`Cannot import image under alias %q: Operation metadata has no "fingerprint" key`, alias)
	}

	reverter := revert.New()
	defer reverter.Fail()

	reverter.Add(func() {
		// Best-effort cleanup of the image created above: the original error below is what's
		// returned/matters here, so this deletion's own error is discarded rather than masking
		// it (DeleteImage already tolerates "not found").
		_ = DeleteImage(conn, fp)
	})

	// The server ignores ImagesPost.Aliases for this file-upload creation path (it's only
	// honored for remote/alias-sourced imports), so the alias must be created as a separate
	// call afterwards, same as the "lxc image import --alias" CLI command does.
	err = conn.Server().CreateImageAlias(api.ImageAliasesPost{
		ImageAliasesEntry: api.ImageAliasesEntry{
			Name:   alias,
			Target: fp,
		},
	})
	if err != nil {
		return "", fmt.Errorf("Cannot create alias %q on imported image %q: %w", alias, fp, err)
	}

	reverter.Success()

	return fp, nil
}

// ImportImageFromURL attempts to create an image on conn whose source is the client-specified
// url. This is always expected to fail: LXD rejects image download from a client-specified URL
// (source.type=url), both client- and server-side.
func ImportImageFromURL(conn *Connection, url string) error {
	req := api.ImagesPost{
		Source: &api.ImagesPostSource{
			ImageSource: api.ImageSource{},
			Type:        "url",
			Mode:        "pull",
			URL:         url, //nolint:staticcheck
		},
	}

	op, err := conn.Server().CreateImage(req, nil)
	if err == nil {
		err = op.Wait()
	}

	if err == nil {
		return errors.New("Importing an image from a client-specified URL unexpectedly succeeded")
	}

	return nil
}

// SetImageProperty sets key=value on the already-existing image identified by fingerprint on conn,
// as a standalone update (not at creation time).
func SetImageProperty(conn *Connection, fingerprint, key, value string) error {
	image, etag, err := conn.Server().GetImage(fingerprint)
	if err != nil {
		return fmt.Errorf("Cannot get image %q: %w", fingerprint, err)
	}

	if image.Properties == nil {
		image.Properties = map[string]string{}
	}

	image.Properties[key] = value

	err = conn.Server().UpdateImage(fingerprint, image.Writable(), etag)
	if err != nil {
		return fmt.Errorf("Cannot update image %q: %w", fingerprint, err)
	}

	return nil
}

// GetImageProperty returns the value of key on the image identified by fingerprint on conn, or ""
// if it isn't set.
func GetImageProperty(conn *Connection, fingerprint, key string) (string, error) {
	image, _, err := conn.Server().GetImage(fingerprint)
	if err != nil {
		return "", fmt.Errorf("Cannot get image %q: %w", fingerprint, err)
	}

	return image.Properties[key], nil
}

// CopyImageToProject copies the image identified by fingerprint from srcConn's project into
// dstConn's project (which must be a different project than srcConn's -- LXD rejects same-project
// copies), under alias, waiting for completion.
func CopyImageToProject(srcConn, dstConn *Connection, fingerprint, alias string) error {
	image, _, err := srcConn.Server().GetImage(fingerprint)
	if err != nil {
		return fmt.Errorf("Cannot get image %q to copy: %w", fingerprint, err)
	}

	op, err := dstConn.Server().CopyImage(srcConn.Server(), *image, &lxdclient.ImageCopyArgs{
		Mode:        "relay",
		CopyAliases: true,
		Aliases:     []api.ImageAlias{{Name: alias}},
	})
	if err != nil {
		return fmt.Errorf("Cannot copy image %q from project %q to project %q: %w", fingerprint, srcConn.Project(), dstConn.Project(), err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot copy image %q from project %q to project %q: %w", fingerprint, srcConn.Project(), dstConn.Project(), err)
	}

	return nil
}

// HasImage reports whether the image identified by fingerprint exists in conn's project.
func HasImage(conn *Connection, fingerprint string) (bool, error) {
	_, _, err := conn.Server().GetImage(fingerprint)
	if err != nil {
		if api.StatusErrorCheck(err, 404) {
			return false, nil
		}

		return false, fmt.Errorf("Cannot get image %q: %w", fingerprint, err)
	}

	return true, nil
}

// ProbePublicImageRemote tries each remote in candidates (in order), returning the first one that
// responds to a GetImageAliases() call, or ok=false if none are reachable.
// Used by the image lifecycle scenario's best-effort registry-import check, which is skipped
// (rather than failed) when no remote is reachable.
func ProbePublicImageRemote(candidates []string) (remote string, ok bool) {
	for _, name := range candidates {
		s, err := ConnectImageServer(name)
		if err != nil {
			continue
		}

		_, err = s.GetImageAliases()
		if err != nil {
			continue
		}

		return name, true
	}

	return "", false
}

// CopyImageFromRegistry resolves remoteAlias (a container-type image) on remote and copies it into
// dstConn's project under alias, returning its fingerprint.
func CopyImageFromRegistry(dstConn *Connection, remote, remoteAlias, alias string) (fingerprint string, err error) {
	s, err := ConnectImageServer(remote)
	if err != nil {
		return "", err
	}

	aliasEntry, _, err := s.GetImageAliasType(string(api.InstanceTypeContainer), remoteAlias)
	if err != nil {
		return "", fmt.Errorf("Cannot resolve alias %q on remote %q: %w", remoteAlias, remote, err)
	}

	image, _, err := s.GetImage(aliasEntry.Target)
	if err != nil {
		return "", fmt.Errorf("Cannot get image %q from remote %q: %w", aliasEntry.Target, remote, err)
	}

	op, err := dstConn.Server().CopyImage(s, *image, &lxdclient.ImageCopyArgs{
		Aliases: []api.ImageAlias{{Name: alias}},
	})
	if err != nil {
		return "", fmt.Errorf("Cannot copy image %q from remote %q: %w", image.Fingerprint, remote, err)
	}

	err = op.Wait()
	if err != nil {
		return "", fmt.Errorf("Cannot copy image %q from remote %q: %w", image.Fingerprint, remote, err)
	}

	return image.Fingerprint, nil
}

// untarAll extracts every entry in the tarball at tarPath into destDir. LXD's exported image
// metadata tarballs are commonly compressed (xz, gzip, bzip2...), so this shells out to GNU tar,
// which auto-detects the compression from the file's content, rather than archive/tar (which only
// reads plain, uncompressed tarballs).
func untarAll(tarPath, destDir string) error {
	cmd := exec.Command("tar", "-xf", tarPath, "-C", destDir)

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("Cannot run tar: %w (%s)", err, out)
	}

	return nil
}

// tarDir packs every file under srcDir into a new tarball at destTar, preserving relative paths.
func tarDir(srcDir, destTar string) error {
	out, err := os.Create(destTar)
	if err != nil {
		return err
	}

	defer func() { _ = out.Close() }()

	tw := tar.NewWriter(out)
	defer func() { _ = tw.Close() }()

	err = filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if path == srcDir {
			return nil
		}

		relPath, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}

		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}

		hdr.Name = relPath

		err = tw.WriteHeader(hdr)
		if err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		f, err := os.Open(path)
		if err != nil {
			return err
		}

		defer func() { _ = f.Close() }()

		_, err = io.Copy(tw, f) //nolint:gosec
		if err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return err
	}

	return tw.Close()
}
