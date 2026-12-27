import { Alert, Box } from '@mui/material';
import { useEffect, useState } from 'react';
import { RadioButtonGroupInput, TextInput } from 'react-admin';
import { useWatch } from 'react-hook-form';
import { apiUrl, httpClient } from '../dataProvider';

export const notifyOnChoices = [
    { id: 'always', name: 'Every time it finishes' },
    { id: 'failure', name: 'Only when it fails' },
    { id: 'success', name: 'Only when it succeeds' },
    { id: 'never', name: 'Never' },
];

export const notifyByChoices = [
    { id: 'all', name: 'Telegram and email' },
    { id: 'telegram', name: 'Only Telegram' },
    { id: 'email', name: 'Only email' },
];

// The API uses an empty value for the first choice.
const emptyAs = (first: string) => ({
    format: (value: any) => value || first,
    parse: (value: any) => (value === first ? '' : value),
});

// When, how and to whom the result of the job is notified.
export const NotificationInput = () => {
    const [enabled, setEnabled] = useState<{ email: boolean; email_default_recipient: boolean; telegram: boolean }>();
    const [notifyOn, notifyBy, ownerEmail] = useWatch({ name: ['notify_on', 'notify_by', 'owner_email'] });
    useEffect(() => {
        httpClient(`${apiUrl}/notification-types`).then(({ json }) => setEnabled(json), () => undefined);
    }, []);

    const sends = notifyOn !== 'never';
    const byTelegram = sends && notifyBy !== 'email';
    const byEmail = sends && notifyBy !== 'telegram';
    const off = enabled && [byTelegram && !enabled.telegram && 'Telegram', byEmail && !enabled.email && 'Email'].filter(Boolean);
    return (
        <>
            <RadioButtonGroupInput
                source="notify_on"
                label="When to notify"
                choices={notifyOnChoices}
                {...emptyAs('always')}
                helperText={false}
            />
            {sends && (
                <RadioButtonGroupInput
                    source="notify_by"
                    label="Notify with"
                    choices={notifyByChoices}
                    {...emptyAs('all')}
                    helperText={false}
                />
            )}
            {!!off?.length && (
                <Alert severity="warning" sx={{ my: 1 }}>
                    {off.join(' and ')} {off.length > 1 ? 'are' : 'is'} switched off for the whole cluster, so
                    nothing is sent that way. An admin can switch {off.length > 1 ? 'them' : 'it'} on in the Notifications page.
                </Alert>
            )}
            {byEmail && enabled?.email && !enabled.email_default_recipient && !ownerEmail && (
                <Alert severity="warning" sx={{ my: 1 }}>
                    There is no default email recipient, so add one here to receive emails.
                </Alert>
            )}
            <Box sx={{ display: 'grid', gridTemplateColumns: { xs: '1fr', md: '1fr 1fr' }, columnGap: 2, mt: 1 }}>
                {byTelegram && (
                    <TextInput
                        source="telegram_chat_id"
                        label="Telegram chats"
                        helperText="Chat IDs or @channel names, separated by commas. Leave empty to use the default chat. The bot must be in each chat."
                    />
                )}
                {byEmail && (
                    <TextInput
                        source="owner_email"
                        label="Email recipients"
                        helperText="Addresses separated by commas. Leave empty to use the default recipient."
                    />
                )}
            </Box>
        </>
    );
};
