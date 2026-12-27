// Negative: function FakeLineComment() {}
/* Negative:
class FakeBlockClass {
  fakeMethod() {}
}
*/

export interface Identifiable<T> {
  id: T;
}

export type CurrencyCode = "USD" | "EUR";

export enum OrderState {
  Open = 1,
  Closed = 2,
}

const fakeStringDecl = "export function FakeInString() {}";
const fakeTemplateDecl = `class FakeInTemplate { run() {} }`;
const annotatedValue: Identifiable<CurrencyCode> = { id: "USD" };

export function computeTotal<T extends number>(
  items: T[],
  taxRate: number,
): number {
  function nestedRound(val: number): number {
    return Math.round(val * 100) / 100;
  }
  return nestedRound(items.length * taxRate);
}

function internalHelper(x: number): number {
  return x + 1;
}

export const formatAmount = (
  value: number,
  code: CurrencyCode,
): string => {
  return `${code}:${value}`;
};

@sealed
export class InvoiceService implements Identifiable<string> {
  id: string = "inv";

  @logged
  public computeTotal(base: number): number {
    return internalHelper(base);
  }

  private secretCalc(n: number): number {
    return n * 2;
  }
}
