import { useEffect, useState } from 'react';
import api, { errorMessage, isUnauthorized } from '../api';
import type { Navigate } from '../App';

// Login redeems the one-time code the URL fragment carries (/login#<code>).
// A browser that is already logged in goes straight to the list.
export default function Login({ navigate }: { navigate: Navigate }) {
  const [error, setError] = useState<string | null>(null);
  const [waiting, setWaiting] = useState(true);

  useEffect(() => {
    let live = true;
    const home = () => {
      window.history.replaceState(null, '', '/');
      navigate('/');
    };
    (async () => {
      const code = window.location.hash.slice(1);
      try {
        if (code) {
          await api.login(code);
        } else if (!(await api.session()).ok) {
          if (live) {
            setWaiting(false);
            setError(null);
          }
          return;
        }
        home();
      } catch (err) {
        if (live) {
          setWaiting(false);
          // A browser that has no session yet is answered with a 401.
          setError(isUnauthorized(err) && !code ? null : errorMessage(err));
        }
      }
    })();
    return () => {
      live = false;
    };
  }, [navigate]);

  return (
    <div className="flex min-h-screen flex-col items-center justify-center gap-3 p-6 text-center">
      <h1 className="text-lg font-semibold text-slate-900 dark:text-slate-100">llmvet</h1>
      {waiting && !error && <p className="text-sm text-slate-500 dark:text-slate-400">Signing in…</p>}
      {!waiting && !error && (
        <p className="max-w-md text-sm text-slate-500 dark:text-slate-400">
          Run <code className="rounded bg-slate-100 px-1 font-mono dark:bg-slate-800">llmvet open</code> in a
          terminal to open your review in this browser.
        </p>
      )}
      {error && (
        <p className="max-w-md text-sm text-red-600 dark:text-red-400">
          {error} Then run <code className="font-mono">llmvet open</code> again.
        </p>
      )}
    </div>
  );
}
