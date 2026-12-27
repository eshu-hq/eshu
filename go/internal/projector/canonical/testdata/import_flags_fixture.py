from typing import TYPE_CHECKING
from .missing import Ghost

if TYPE_CHECKING:
    import collections


def late():
    import json
    return json
