/*
Copyright 2025 Kubotal

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"kubocd/internal/kubopackage"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"
)

// testPackageTag is the single tag used by every test package.
const testPackageTag = "0.1.0"

// registerTestPackage builds a fake package artifact (original.yaml +
// status.yaml in a tar.gz served over HTTP) and registers it in the flux
// simulator, so a Release referencing '<repository>:0.1.0' becomes deployable.
func registerTestPackage(repository, packageYAML string) {
	tag := testPackageTag
	// Build status.yaml: a dummy chart reference per module
	var pck map[string]interface{}
	err := yaml.Unmarshal([]byte(packageYAML), &pck)
	Expect(err).NotTo(HaveOccurred(), "invalid test package YAML")
	chartByModule := make(map[string]kubopackage.ChartRef)
	modules, _ := pck["modules"].([]interface{})
	for idx, moduleAny := range modules {
		module, _ := moduleAny.(map[string]interface{})
		name, _ := module["name"].(string)
		if name == "" {
			name = fmt.Sprintf("module%02d", idx)
		}
		chartByModule[name] = kubopackage.ChartRef{Name: "dummy", Version: "1.0.0"}
	}
	status := &kubopackage.Status{
		ApiVersion:    "v1alpha1",
		ChartByModule: chartByModule,
	}
	statusYAML, err := yaml.Marshal(status)
	Expect(err).NotTo(HaveOccurred())

	// Build the tar.gz archive in memory
	var buf bytes.Buffer
	gzWriter := gzip.NewWriter(&buf)
	tarWriter := tar.NewWriter(gzWriter)
	for name, content := range map[string][]byte{
		"original.yaml": []byte(packageYAML),
		"status.yaml":   statusYAML,
	} {
		err = tarWriter.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0644,
			Size: int64(len(content)),
		})
		Expect(err).NotTo(HaveOccurred())
		_, err = tarWriter.Write(content)
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(tarWriter.Close()).To(Succeed())
	Expect(gzWriter.Close()).To(Succeed())

	// Serve it and register the artifact
	digest := sha256.Sum256(buf.Bytes())
	digestHex := hex.EncodeToString(digest[:])
	fileName := fmt.Sprintf("%s-%s-%s.tar.gz", strings.ReplaceAll(repository, "/", "-"), tag, digestHex[:8])
	err = os.WriteFile(filepath.Join(artifactDir, fileName), buf.Bytes(), 0644)
	Expect(err).NotTo(HaveOccurred())

	simulator.registerArtifact(fmt.Sprintf("oci://%s", repository), tag, &simulatedArtifact{
		url:      fmt.Sprintf("%s/%s", pkgServer.URL, fileName),
		digest:   fmt.Sprintf("sha256:%s", digestHex),
		revision: fmt.Sprintf("%s@sha256:%s", tag, digestHex),
	})
}
