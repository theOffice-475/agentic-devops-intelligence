export async function apiRequest<T>(
  token: string,
  path: string,
  init: RequestInit = {},
): Promise<T> {
  const headers = new Headers(init.headers)
  headers.set('Authorization', `Bearer ${token}`)

  if (init.body !== undefined) {
    headers.set('Content-Type', 'application/json')
  }

  const response = await fetch(`/v1${path}`, { ...init, headers })
  const responseText = await response.text()
  let payload: unknown

  if (responseText) {
    try {
      payload = JSON.parse(responseText)
    } catch {
      throw new Error(`The API returned an unreadable response (${response.status}).`)
    }
  }

  if (!response.ok) {
    const body = payload as
      | { error?: { code?: string; message?: string }; message?: string }
      | undefined
    throw new Error(
      body?.error?.message ??
        body?.message ??
        `Request failed with status ${response.status}.`,
    )
  }

  return payload as T
}

export function jsonBody(value: unknown): string {
  return JSON.stringify(value)
}
