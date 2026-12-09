import { useState } from 'react'
import { KeyRound } from 'lucide-react'
import { apiFetch } from '../utils/config'

// Changes the account password. The server ends every other session, so other
// devices have to sign in again with the new password.
export function ChangePasswordForm() {
  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [confirmPassword, setConfirmPassword] = useState('')
  const [saving, setSaving] = useState(false)
  const [status, setStatus] = useState<{ ok: boolean; text: string } | null>(null)

  const mismatch = confirmPassword !== '' && confirmPassword !== newPassword

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (mismatch || !currentPassword || !newPassword) return
    setSaving(true)
    setStatus(null)
    try {
      const res = await apiFetch('/api/auth/password', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ currentPassword, newPassword }),
      })
      if (res.ok) {
        setCurrentPassword('')
        setNewPassword('')
        setConfirmPassword('')
        setStatus({ ok: true, text: 'Password changed. Your other devices were signed out.' })
      } else {
        const data = await res.json().catch(() => null)
        setStatus({ ok: false, text: data?.error?.message || 'Could not change password' })
      }
    } catch {
      setStatus({ ok: false, text: 'Cannot reach the server' })
    } finally {
      setSaving(false)
    }
  }

  const inputClass =
    'w-full px-4 py-2.5 rounded-xl bg-black/40 text-slate-100 border border-white/10 text-sm focus:outline-none focus:border-emerald-500/60 focus:ring-2 focus:ring-emerald-500/20'

  return (
    <form onSubmit={handleSubmit} className="p-5 rounded-2xl bg-white/[0.03] border border-white/10 space-y-4">
      <div className="flex items-center gap-3">
        <div className="w-10 h-10 rounded-xl bg-emerald-500/10 text-emerald-400 border border-emerald-500/20 flex items-center justify-center shrink-0">
          <KeyRound size={18} />
        </div>
        <div>
          <h4 className="text-sm font-bold text-slate-100">Change Password</h4>
          <p className="text-xs text-slate-400">At least 8 characters with a letter, a number, and a symbol</p>
        </div>
      </div>

      <label className="block space-y-1.5">
        <span className="text-xs font-bold uppercase tracking-wider text-slate-300">Current password</span>
        <input
          type="password"
          autoComplete="current-password"
          value={currentPassword}
          onChange={(e) => setCurrentPassword(e.target.value)}
          className={inputClass}
          required
        />
      </label>
      <label className="block space-y-1.5">
        <span className="text-xs font-bold uppercase tracking-wider text-slate-300">New password</span>
        <input
          type="password"
          autoComplete="new-password"
          value={newPassword}
          onChange={(e) => setNewPassword(e.target.value)}
          className={inputClass}
          minLength={8}
          required
        />
      </label>
      <label className="block space-y-1.5">
        <span className="text-xs font-bold uppercase tracking-wider text-slate-300">Confirm new password</span>
        <input
          type="password"
          autoComplete="new-password"
          value={confirmPassword}
          onChange={(e) => setConfirmPassword(e.target.value)}
          className={inputClass}
          aria-invalid={mismatch}
          required
        />
        {mismatch && <span className="text-xs text-rose-400">Passwords do not match</span>}
      </label>

      {status && (
        <p role="status" className={`text-xs ${status.ok ? 'text-emerald-400' : 'text-rose-400'}`}>
          {status.text}
        </p>
      )}

      <div className="flex justify-end">
        <button
          type="submit"
          disabled={saving || mismatch || !currentPassword || !newPassword || !confirmPassword}
          className="px-5 py-2.5 rounded-xl bg-emerald-600 hover:bg-emerald-500 disabled:opacity-50 disabled:cursor-not-allowed text-white text-xs font-bold cursor-pointer transition-colors"
        >
          {saving ? 'Saving…' : 'Change Password'}
        </button>
      </div>
    </form>
  )
}
