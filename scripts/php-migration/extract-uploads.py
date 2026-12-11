#!/usr/bin/env python3
"""Stage legacy uploads from the two verified backup tarballs."""

import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import tarfile


def verify_upload(path, expected):
    with path.open("rb") as data:
        digest = hashlib.sha256()
        for chunk in iter(lambda: data.read(1024 * 1024), b""):
            digest.update(chunk)
    if digest.hexdigest() != expected:
        raise ValueError("staged file hash mismatch")


def copy_uploads(tar_path, prefix, destination, seen):
    with tarfile.open(tar_path, "r|gz") as backup:
        for entry in backup:
            name = PurePosixPath(entry.name)
            if not name.is_relative_to(prefix) or not entry.isfile():
                continue
            relative = name.relative_to(prefix)
            if relative.is_absolute() or ".." in relative.parts:
                raise ValueError("unsafe legacy upload path")
            source_path = destination.joinpath(*relative.parts)
            stored_path = "uploads/" + relative.as_posix()
            if stored_path in seen:
                raise ValueError("duplicate legacy upload path")
            digest = hashlib.sha256()
            source_path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
            with backup.extractfile(entry) as data, source_path.open("xb") as output:
                for chunk in iter(lambda: data.read(1024 * 1024), b""):
                    digest.update(chunk)
                    output.write(chunk)
            seen[stored_path] = dict(path=stored_path, size=entry.size, sha256=digest.hexdigest())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("backup_directory", type=Path)
    parser.add_argument("output_directory", type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    staging = args.output_directory.with_name(args.output_directory.name + ".building")
    if args.output_directory.exists():
        raise FileExistsError(args.output_directory)
    staging.mkdir(mode=0o700)
    seen = {}
    try:
        copy_uploads(args.backup_directory / "php-site.tar.gz", PurePosixPath("www.nextbuf.com/uploads"),
                     staging / "uploads", seen)
        copy_uploads(args.backup_directory / "php-linked-default-uploads.tar.gz", PurePosixPath("."),
                     staging / "uploads", seen)
        with (staging / "manifest.jsonl").open("x", encoding="utf-8", newline="\n") as output:
            for name in sorted(seen):
                item = seen[name]
                verify_upload(staging / item["path"], item["sha256"])
                output.write(json.dumps(item, ensure_ascii=False) + "\n")
        staging.rename(args.output_directory)
    except BaseException:
        shutil.rmtree(staging)
        raise
    print(f"Verified {len(seen)} staged uploads ({sum(x['size'] for x in seen.values())} bytes).")


if __name__ == "__main__":
    main()
