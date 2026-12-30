"""Stand-in rules: one that works, and one for each way to break the contract."""
import os
import sys


def labels_fit(input, answer):
    """No label is wider than its box."""
    width = input["width"]
    return {"faults": [f"«{label}» is wider than {width}" for label in answer["labels"] if len(label) > width]}


def sees_a_key(input, answer):
    """It sees nothing of the environment."""
    return {"faults": [name for name in ("CHEAPSHOT_TEST_KEY", "HOME") if name in os.environ]}


def warns(input, answer):
    """It writes to standard error."""
    print("something is odd", file=sys.stderr)
    return {"faults": []}


def fails(input, answer):
    """It ends by itself."""
    sys.exit(3)


def says_more(input, answer):
    """It writes to standard output."""
    print("{}")
    return {"faults": []}


def says_nothing_of_faults(input, answer):
    """It names no faults."""
    return {}


def says_another_key(input, answer):
    """It says more than faults."""
    return {"faults": [], "notes": []}


def gives_an_empty_sentence(input, answer):
    """A fault without a word."""
    return {"faults": [""]}
