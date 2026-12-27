// Negative: function FakeJSLineComment() {}
/* Negative:
class FakeJSBlockClass {
  noop() {}
}
*/

const fakeJSString = "function FakeJSString() {}";
const fakeJSTemplate = `class FakeJSTemplate { run() {} }`;

export function transformList(
  items,
  factor,
) {
  function innerScale(x) {
    return x * factor;
  }
  return items.map(innerScale);
}

function localHelper(v) {
  return v + 1;
}

export const formatTag = (
  prefix,
  name,
) => `${prefix}:${name}`;

export class BaseRunner {
  run(input) {
    return localHelper(input);
  }
}

export class JobRunner extends BaseRunner {
  transformList(items) {
    return items.slice();
  }

  _privateStep(x) {
    return x;
  }
}
