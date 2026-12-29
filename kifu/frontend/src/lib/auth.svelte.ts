// Simple Svelte 5 reactive auth store with access/refresh token support
class AuthStore {
  username = $state<string | null>(localStorage.getItem("kifu_username"));
  userId = $state<string | null>(localStorage.getItem("kifu_userid"));
  isLoaded = $state<boolean>(false);

  // Deduplicate concurrent refresh attempts across parallel API requests
  private refreshPromise: Promise<boolean> | null = null;

  get isLoggedIn(): boolean {
    return this.userId !== null;
  }

  setLogin(username: string, userId: string): void {
    this.username = username;
    this.userId = userId;
    localStorage.setItem("kifu_username", username);
    localStorage.setItem("kifu_userid", userId);
  }

  private getCsrfToken(): string | null {
    if (typeof document === "undefined") return null;
    const match = document.cookie.match(/(?:^|; )csrf_token=([^;]*)/);
    return match && match[1] ? decodeURIComponent(match[1]) : null;
  }

  private buildHeaders(initHeaders?: HeadersInit, body?: BodyInit | null): Headers {
    const headers = new Headers(initHeaders);
    const csrf = this.getCsrfToken();
    if (csrf) {
      headers.set("X-CSRF-Token", csrf);
    }
    if (!headers.has("Content-Type") && !(body instanceof Blob) && !(body instanceof FormData)) {
      headers.set("Content-Type", "application/json");
    }
    return headers;
  }

  async refreshSession(): Promise<boolean> {
    if (this.refreshPromise) {
      return this.refreshPromise;
    }

    this.refreshPromise = (async () => {
      try {
        const res = await fetch("/api/auth/refresh", {
          method: "POST",
          headers: this.buildHeaders(),
        });
        if (!res.ok) {
          this.clearAuth();
          return false;
        }
        const data = await res.json().catch(() => null);
        if (data?.user?.id && data?.user?.username) {
          this.setLogin(data.user.username, data.user.id);
        }
        return true;
      } catch (e) {
        console.error("Failed to refresh session:", e);
        return false;
      } finally {
        this.refreshPromise = null;
      }
    })();

    return this.refreshPromise;
  }

  async fetchWithAuth(input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> {
    const res = await fetch(input, {
      ...init,
      headers: this.buildHeaders(init.headers, init.body),
    });

    if (res.status !== 401) {
      return res;
    }

    const refreshed = await this.refreshSession();
    if (!refreshed) {
      return res;
    }

    // Retry once with refreshed access token and latest CSRF token
    return fetch(input, {
      ...init,
      headers: this.buildHeaders(init.headers, init.body),
    });
  }

  async checkAuth(): Promise<void> {
    try {
      const res = await this.fetchWithAuth("/api/auth/me");
      if (res.ok) {
        const user = await res.json();
        this.setLogin(user.username, user.id);
      } else {
        this.clearAuth();
      }
    } catch (e) {
      console.error(e);
      this.clearAuth();
    } finally {
      this.isLoaded = true;
    }
  }

  async logout(): Promise<void> {
    try {
      await fetch("/api/auth/logout", {
        method: "POST",
        headers: this.buildHeaders(),
      });
    } catch (e) {
      console.error(e);
    }
    this.clearAuth();
  }

  private clearAuth(): void {
    this.username = null;
    this.userId = null;
    localStorage.removeItem("kifu_username");
    localStorage.removeItem("kifu_userid");
  }
}

export const auth = new AuthStore();
