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
	// Image as written in the Pod spec.
	Image string `json:"image"`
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
	// ImageIDs: the digests the kubelets report for it. More than one for
	// a tag: the Pods run different images under the same name (a
	// mutable tag was pushed again).
	ImageIDs []string `json:"imageIDs"`
	// Floating: no tag, or latest: which image runs depends on when the
	// node pulled it.
	Floating bool `json:"floating,omitempty"`
}

// images serves the images of the stored Pods which are not finished.
func (s *Server) images(w http.ResponseWriter, r *http.Request) {
	type acc struct {
		Image
		workloads map[string]bool
		ids       map[string]bool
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
		for _, st := range append(slices.Clone(p.Status.InitContainerStatuses), p.Status.ContainerStatuses...) {
			idOf[st.Name] = st.ImageID
		}
		seen := map[string]bool{}
		for _, c := range append(slices.Clone(p.Spec.InitContainers), p.Spec.Containers...) {
			a, ok := byImage[c.Image]
			if !ok {
				a = &acc{Image: parseImage(c.Image), workloads: map[string]bool{}, ids: map[string]bool{}}
				byImage[c.Image] = a
			}
			a.Containers++
			if !seen[c.Image] {
				seen[c.Image] = true
				a.Pods++
			}
			a.workloads[workload] = true
			if id := idOf[c.Name]; id != "" {
				a.ids[digestOf(id)] = true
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

// parseImage splits an image reference into repository, tag and digest.
func parseImage(image string) Image {
	img := Image{Image: image, Repository: image}
	if repo, digest, ok := strings.Cut(image, "@"); ok {
		img.Repository, img.Digest = repo, digest
	}
	// A tag follows the last colon after the last slash (a colon before
	// it is a registry port).
	if i := strings.LastIndex(img.Repository, ":"); i > strings.LastIndex(img.Repository, "/") {
		img.Repository, img.Tag = img.Repository[:i], img.Repository[i+1:]
	}
	img.Floating = img.Digest == "" && (img.Tag == "" || img.Tag == "latest")
	return img
}

// digestOf returns the digest of an imageID (docker-pullable://repo@sha256:x,
// repo@sha256:x, or sha256:x).
func digestOf(imageID string) string {
	if _, d, ok := strings.Cut(imageID, "@"); ok {
		return d
	}
	return strings.TrimPrefix(imageID, "docker://")
}
