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

package connections

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// secretCopyPrefix namespaces the local copies of connection Secrets, so a
// human reading a namespace can tell them apart from hand-managed Secrets.
const secretCopyPrefix = "kubocd-conn-"

// secretCopyDigestLength is the length of the disambiguating suffix.
const secretCopyDigestLength = 8

// secretCopyMaxBaseLength keeps the whole name within the 253 characters of a
// resource name, suffix and separator included.
const secretCopyMaxBaseLength = 253 - len(secretCopyPrefix) - secretCopyDigestLength - 1

// SecretCopy describes a Secret which must be replicated into the CONSUMER
// namespace of a release. A Pod cannot mount a Secret from another namespace,
// so a connection whose credentials live elsewhere is only usable through a
// copy.
type SecretCopy struct {
	// Connection owning the credentials (empty Namespace: ClusterConnection)
	Connection Key
	// SourceName/SourceNamespace locate the Secret declared by the connection
	SourceName      string
	SourceNamespace string
	// LocalName/LocalNamespace locate the copy. The namespace is the CONSUMER
	// one (spec.targetNamespace of the release), where the pods run: this is
	// the only place a copy is of any use, and it is not necessarily the
	// namespace holding the Release object.
	LocalName      string
	LocalNamespace string
}

// SecretCopyName derives the name of the local copy of the Secret of a
// connection. DETERMINISTIC by construction: two reconciles of the same release
// must converge on the same object instead of piling up copies.
// The digest suffix disambiguates two connections sharing a name in distinct
// namespaces (or a namespaced one and a cluster-scoped one) consumed by a single
// release: without it the second copy would silently overwrite the first, and a
// consumer would mount the credentials of another service.
func SecretCopyName(connection Key) string {
	digest := sha256.Sum256([]byte(connection.String()))
	base := connection.Name
	if len(base) > secretCopyMaxBaseLength {
		base = base[:secretCopyMaxBaseLength]
	}
	return fmt.Sprintf("%s%s-%s", secretCopyPrefix, base, hex.EncodeToString(digest[:])[:secretCopyDigestLength])
}

// addSecretCopy records a Secret to replicate, ignoring the duplicates: a
// release referencing the same connection from several parameters needs a
// single copy.
func (r *ReleaseResolution) addSecretCopy(wanted SecretCopy) {
	for _, existing := range r.SecretCopies {
		if existing.LocalName == wanted.LocalName && existing.LocalNamespace == wanted.LocalNamespace {
			return
		}
	}
	r.SecretCopies = append(r.SecretCopies, wanted)
}

// SecretSourceKeys returns the source Secrets of the copies, as watch keys: a
// rotation of one of them must reach the copies of every consumer.
func (r *ReleaseResolution) SecretSourceKeys() []Key {
	keys := make([]Key, 0, len(r.SecretCopies))
	for _, entry := range r.SecretCopies {
		keys = append(keys, Key{Namespace: entry.SourceNamespace, Name: entry.SourceName})
	}
	return keys
}
