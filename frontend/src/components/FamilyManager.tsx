import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import api, { errorMessage } from '../api';
import { useAuth } from '../AuthContext';
import { useFamily } from '../useFamily';
import type { FamilyUser } from '../family';
import EmailAddresses from './EmailAddresses';
import RemovedPeople from './RemovedPeople';
import type { PersonEmail } from '../inbox';
import Section from './Section';
import { ask } from '../confirm';

// Parents only: the family as the family hub lists it for this app, with what only this app knows about each person
// (Jugendlohn or dependent, receipt-mail addresses). People, names and PINs are added and changed in the hub.
export default function FamilyManager() {
    const { t } = useTranslation();
    const { user } = useAuth();
    const { users, reload } = useFamily();
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');

    // Addresses receipt mails are taken from (issue #57)
    const [emails, setEmails] = useState<PersonEmail[]>([]);
    const loadEmails = useCallback(() => {
        api.get('/api/v1/emails')
            .then(response => setEmails(response.data))
            .catch(err => setError(errorMessage(err, t('emails.failed'))));
    }, [t]);
    useEffect(loadEmails, [loadEmails]);

    const describe = (member: FamilyUser) => {
        if (member.role === 'PARENT') return t('family.parent');
        return member.has_allowance ? t('family.ownAllowance') : t('family.noOwnMoney');
    };

    const members = [...users].sort((a, b) =>
        a.role === b.role ? a.username.localeCompare(b.username) : a.role === 'PARENT' ? -1 : 1
    );

    const showResult = (message: string) => {
        setError('');
        setNotice(message);
        reload();
    };

    const setAllowance = async (member: FamilyUser, hasAllowance: boolean) => {
        if (!hasAllowance && !await ask(t('family.confirmRemoveAllowance', { name: member.username }), { confirmLabel: t('common.continue'), danger: false })) return;
        try {
            await api.put(`/api/v1/users/${member.id}`, { has_allowance: hasAllowance });
            showResult(t(hasAllowance ? 'family.allowanceGiven' : 'family.allowanceRemoved', { name: member.username }));
        } catch (err) {
            setNotice('');
            setError(errorMessage(err, t('family.updateFailed')));
        }
    };

    return (
        <Section id="family" title={t('family.title')}>
            <p className="text-muted mb-6 text-sm">{t('family.intro')}</p>

            {(error || notice) && (
                // Said as what it is, not only by the tint's hue (light themes minors)
                <div role={error ? 'alert' : 'status'} className={`mb-4 p-3 rounded-lg flex justify-between items-center border ${error
                    ? 'bg-danger/20 border-danger/50 text-ink'
                    : 'bg-success/20 border-success/50 text-ink'
                    }`}>
                    <span>{error || notice}</span>
                    <button onClick={() => { setError(''); setNotice(''); }} className="hover:text-ink" aria-label={t('family.dismiss')}>✕</button>
                </div>
            )}

            <div className="space-y-3 mb-8">
                {members.map(member => (
                    <div key={member.id} className="p-4 bg-surface rounded-lg">
                        <div className="flex flex-wrap justify-between items-center gap-3">
                            <div>
                                <h3 className="font-semibold">
                                    {member.username}
                                    {member.id === user?.id && <span className="ml-2 text-xs font-normal text-muted">{t('family.you')}</span>}
                                </h3>
                                <p className="text-sm text-muted">{describe(member)}</p>
                            </div>
                            <div className="flex gap-3 text-sm">
                                {member.role === 'CHILD' && member.has_allowance && (
                                    <button onClick={() => void setAllowance(member, false)} className="text-muted hover:text-ink">
                                        {t('family.removeAllowance')}
                                    </button>
                                )}
                                {member.role === 'CHILD' && !member.has_allowance && (
                                    <button onClick={() => void setAllowance(member, true)} className="btn-primary text-sm">
                                        {t('family.giveAllowance')}
                                    </button>
                                )}
                            </div>
                        </div>

                        <EmailAddresses member={member} addresses={emails.filter(e => e.user_id === member.id)}
                            onChanged={loadEmails} />
                    </div>
                ))}
            </div>

            <RemovedPeople onChanged={showResult} />
        </Section>
    );
}
