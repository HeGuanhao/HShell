package update

import "crypto/ed25519"

// Public verification key for the MSI channel. Never accept a raw EXE manifest.
const publicKey = "byZ/9MWIIXcK8oGKlz21aRsouaeTf6Aj55hkyq5OGJU="

// IsReleaseKey lets the publisher check a backup before installing it.
func IsReleaseKey(pub ed25519.PublicKey) bool { return releaseKey().Equal(pub) }
