#!/usr/bin/env python3
"""Stands in for ssh in the tests: a GPU box with a service on GPU 0, a job on GPU 2 and six idle GPUs."""
import sys

if "downbox" in sys.argv:
    sys.exit("ssh: connect to host downbox port 22: Connection refused")
for i in range(8):
    print("%d, GPU-%d, %d, 81559, %d" % (i, i, {0: 31000, 2: 62000}.get(i, 4), 90 if i == 2 else 0))
print("==apps\nGPU-0, 100, 30980\nGPU-2, 200, 61980\n==ps")
print("  100     1 root     90000 python3 -m fer --embed-model Qwen/Embed-8B --api-key sk-secret")
print("  200     1 root     600 python train.py --hf_token hf_secret")
