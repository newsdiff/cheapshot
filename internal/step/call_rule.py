"""Calls one function of a script with the records on standard input, or describes them all when none is named."""
import importlib.util
import inspect
import json
import os
import sys

script, *named = sys.argv[1:]
os.environ.clear()
# After the library, so that no file of a project stands in for a part of it.
sys.path.append(os.path.dirname(script))
# No import can ask for this name: a script may be called as a module that it, or a file it imports, needs.
spec = importlib.util.spec_from_file_location("<rule>", script)
module = sys.modules[spec.name] = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
# What the script imports is no rule of its own.
functions = {name: value for name, value in vars(module).items()
             if inspect.isfunction(value) and value.__module__ == module.__name__}
if named:
    result = functions[named[0]](**json.load(sys.stdin))
else:
    result = {name: {"sentence": " ".join((function.__doc__ or "").split()),
                     "takes": list(inspect.signature(function).parameters)} for name, function in functions.items()}
json.dump(result, sys.stdout, ensure_ascii=False)
