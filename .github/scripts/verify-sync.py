#!/usr/bin/env python3
"""Check the locally built Sync image without registry credentials or publication."""
import json
import sys

with open(sys.argv[1]) as source:
    image, = json.load(source)
assert (image["Os"], image["Architecture"]) == ("linux", "amd64"), image
assert image["Config"]["User"] == "65532:65532", image
labels = image["Config"]["Labels"]
assert labels["org.opencontainers.image.revision"] == sys.argv[2], labels
assert labels["org.opencontainers.image.version"] == sys.argv[3], labels
print(image["Id"], image["Os"], image["Architecture"], labels)
