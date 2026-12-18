/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** The build version, injected by the Vite and vitest configs. */
  readonly SUIRO_VERSION: string;
  /** The mock build's scenario when the URL names none; unset means `default`. */
  readonly VITE_MOCK_SCENARIO?: string;
}
