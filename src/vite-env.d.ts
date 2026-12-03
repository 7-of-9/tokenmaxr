/// <reference types="vite/client" />

declare const __BUILD_TIME__: string
declare const __AGENTS_API_ORIGIN__: string
declare const __CV_DISCOVERABLE__: boolean
declare const __LOCKDOWN__: boolean

// Google Analytics gtag.js
interface Window {
  gtag?: (
    command: 'event',
    action: string,
    params?: {
      description?: string
      fatal?: boolean
      [key: string]: any
    }
  ) => void
}
/** True in a build of the gallery for another site (the private gallery): this site's folders, documents,
 *  captions and notices are compiled out of it. */
declare const __EXTERNAL_GALLERY__: boolean
