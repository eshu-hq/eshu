import { useState } from "react";

export const useCleanHandler = (): number => {
  const [value] = useState<number>(0);
  return value;
};
