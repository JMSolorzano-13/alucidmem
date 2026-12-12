"""Module docstring mentioning fake_call(x) and other_name."""
import os
import json as js
from collections import OrderedDict, defaultdict as dd

LIMIT = 10


def helper(value, scale=2):
    # comment mentioning helper(value) must not count
    return value * scale


class Base:
    registry = {}

    def run(self, *args, **kwargs):
        raise NotImplementedError


class Worker(Base):
    """Doc: calls helper(1) in prose."""

    def __init__(self, name):
        self.name = name
        self.items = OrderedDict()

    @property
    def label(self):
        return f"{self.name}:{helper(len(self.items))}"

    @staticmethod
    def build(name, *, verbose=False):
        w = Worker(name)
        if verbose:
            print(f"built {w.label!r} with {LIMIT:>4}")
        return w

    def run(self, *args, **kwargs):
        text = "helper(2) inside a string"
        raw = r"\d+ helper(3)"
        data = js.dumps({"k": helper(3), "n": len(args)})
        total = sum(helper(x) for x in range(LIMIT) if x % 2 == 0)
        mapping = dd(list)
        mapping["a"].append(self.helper_method(total))
        try:
            os.path.join(text, raw, data)
        except (ValueError, OSError) as exc:
            print(exc)
        return [helper(i) for i in range(3)], mapping

    def helper_method(self, n):
        return helper(n,
                      scale=3)


def main():
    w = Worker.build("x", verbose=True)
    w.run(1, 2)
    fn = lambda q: helper(q)
    return fn(LIMIT)


if __name__ == "__main__":
    main()
