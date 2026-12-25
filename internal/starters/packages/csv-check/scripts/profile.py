"""Read a delimited file with a header. Print aggregate statistics only."""
import argparse
import csv
import json
from collections import Counter


def profile(stream, delimiter, keys):
    rows = csv.reader(stream, delimiter=delimiter, strict=True)
    header = next(rows, None)
    if not header or any(not h.strip() for h in header):
        raise ValueError("Missing or blank header")
    if len(set(header)) != len(header):
        raise ValueError("Duplicate column name")
    if len(set(keys)) != len(keys) or any(k not in header for k in keys):
        raise ValueError("Key names must be distinct header columns")
    key_cols = [header.index(k) for k in keys]
    missing = [0] * len(header)
    counts = Counter()
    valid = malformed = blank = 0
    for row in rows:
        if len(row) != len(header):
            malformed += 1
            continue
        valid += 1
        for i, value in enumerate(row):
            if not value.strip():
                missing[i] += 1
        if key_cols:
            key = tuple(row[i] for i in key_cols)
            if all(value.strip() for value in key):
                counts[key] += 1
            else:
                blank += 1
    result = dict(records=valid+malformed, valid_width=valid, wrong_width=malformed,
                  blank_by_column=dict(zip(header, missing)))
    if key_cols:
        result.update(blank_key_rows=blank, distinct_complete_keys=len(counts),
                      duplicate_key_groups=sum(n > 1 for n in counts.values()),
                      extra_duplicate_rows=valid-blank-len(counts))
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("file")
    parser.add_argument("--tsv", action="store_true")
    parser.add_argument("--encoding", default="utf-8-sig")
    parser.add_argument("--key", action="append", default=[])
    args = parser.parse_args()
    try:
        with open(args.file, encoding=args.encoding, newline="") as stream:
            report = profile(stream, "\t" if args.tsv else ",", args.key)
    except (OSError, UnicodeError, LookupError, ValueError, csv.Error) as exc:
        parser.error(str(exc))
    print(json.dumps(report, ensure_ascii=False))
