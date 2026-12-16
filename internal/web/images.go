package web

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/usage"
)

// Image is a container image as the stored Pods use it.
type Image struct {
	// Image: the normalized name (docker.io/library/nginx:latest for
	// nginx); Spellings: as the Pod specs write it.
	Image     string   `json:"image"`
	Spellings []string `json:"spellings"`
	// Repository and Tag of Image; Tag "" if it has none (latest), Digest
	// if pinned by digest (@sha256:...).
	Repository string `json:"repository"`
	Tag        string `json:"tag,omitempty"`
	Digest     string `json:"digest,omitempty"`
	// Pods and Containers which use it (not finished Pods).
	Pods       int `json:"pods"`
	Containers int `json:"containers"`
	// Workloads: "namespace Kind/name", sorted.
	Workloads []string `json:"workloads"`
	// ImageIDs: the registry digests the kubelets report for it. More
	// than one: the Pods run different images under the same name
	// (usually a tag pushed again). LocalIDs: image IDs without a registry
	// digest (images loaded onto nodes, not pulled): not comparable.
	ImageIDs []string `json:"imageIDs"`
	LocalIDs int      `json:"localIDs,omitempty"`
	// Floating: no tag, or latest: which image runs depends on when the
	// node pulled it.
	Floating bool `json:"floating,omitempty"`
}

// images serves the images of the stored Pods which are not finished.
func (s *Server) images(w http.ResponseWriter, r *http.Request) {
	type acc struct {
		Image
		workloads, ids, local, spellings map[string]bool
	}
	byImage := map[string]*acc{}
	err := s.Store.LiveObjectsOf(r.Context(), podResource, func(row store.ObjectRow, data []byte) error {
		var p corev1.Pod
		if err := json.Unmarshal(data, &p); err != nil {
			return nil //nolint:nilerr // not decodable: not counted
		}
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			return nil
		}
		var meta unstructured.Unstructured
		meta.SetName(p.Name)
		meta.SetLabels(p.Labels)
		meta.SetOwnerReferences(p.OwnerReferences)
		kind, name := usage.Owner(&meta, row.Name)
		workload := row.Namespace + " " + kind + "/" + name
		idOf := map[string]string{}
		statuses := append(slices.Clone(p.Status.InitContainerStatuses), p.Status.ContainerStatuses...)
		for _, st := range append(statuses, p.Status.EphemeralContainerStatuses...) {
			idOf[st.Name] = st.ImageID
		}
		images := map[string]string{} // container name: image
		for _, c := range append(slices.Clone(p.Spec.InitContainers), p.Spec.Containers...) {
			images[c.Name] = c.Image
		}
		for _, c := range p.Spec.EphemeralContainers {
			images[c.Name] = c.Image
		}
		seen := map[string]bool{}
		for name, image := range images {
			img := parseImage(image)
			a, ok := byImage[img.Image]
			if !ok {
				a = &acc{Image: img, workloads: map[string]bool{}, ids: map[string]bool{}, local: map[string]bool{}, spellings: map[string]bool{}}
				byImage[img.Image] = a
			}
			a.spellings[image] = true
			a.Containers++
			if !seen[img.Image] {
				seen[img.Image] = true
				a.Pods++
			}
			a.workloads[workload] = true
			if id := idOf[name]; id != "" {
				if d, registry := digestOf(id); registry {
					a.ids[d] = true
				} else {
					a.local[d] = true
				}
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	result := make([]Image, 0, len(byImage))
	for _, a := range byImage {
		img := a.Image
		img.Workloads = sortedKeys(a.workloads)
		img.ImageIDs = sortedKeys(a.ids)
		img.LocalIDs = len(a.local)
		img.Spellings = sortedKeys(a.spellings)
		result = append(result, img)
	}
	slices.SortFunc(result, func(a, b Image) int { return cmp.Compare(a.Image, b.Image) })
	s.writeJSON(w, result)
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// parseImage splits an image reference into repository, tag and digest,
// normalized like the container runtimes do: nginx is
// docker.io/library/nginx:latest.
func parseImage(image string) Image {
	img := Image{Repository: image}
	if repo, digest, ok := strings.Cut(image, "@"); ok {
		img.Repository, img.Digest = repo, digest
	}
	// A tag follows the last colon after the last slash (a colon before
	// it is a registry port).
	if i := strings.LastIndex(img.Repository, ":"); i > strings.LastIndex(img.Repository, "/") {
		img.Repository, img.Tag = img.Repository[:i], img.Repository[i+1:]
	}
	first, rest, hasSlash := strings.Cut(img.Repository, "/")
	switch {
	case !hasSlash:
		img.Repository = "docker.io/library/" + img.Repository
	case !strings.ContainsAny(first, ".:") && first != "localhost":
		img.Repository = "docker.io/" + first + "/" + rest
	}
	img.Floating = img.Digest == "" && (img.Tag == "" || img.Tag == "latest")
	if img.Tag == "" && img.Digest == "" {
		img.Tag = "latest"
	}
	img.Image = img.Repository
	if img.Tag != "" {
		img.Image += ":" + img.Tag
	}
	if img.Digest != "" {
		img.Image += "@" + img.Digest
	}
	return img
}

// digestOf returns the digest of an imageID, and whether it is a registry
// digest (docker-pullable://repo@sha256:x, repo@sha256:x), not a local
// image ID (sha256:x, docker://sha256:x) which differs between nodes.
func digestOf(imageID string) (string, bool) {
	if _, d, ok := strings.Cut(imageID, "@"); ok {
		return d, true
	}
	return strings.TrimPrefix(imageID, "docker://"), false
}
