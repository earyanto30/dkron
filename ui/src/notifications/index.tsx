import { useEffect, useState } from 'react';
import {
    BooleanInput,
    CanAccess,
    FormDataConsumer,
    NumberInput,
    PasswordInput,
    SaveButton,
    SimpleForm,
    TextInput,
    Title,
    Toolbar,
    email,
    maxValue,
    minValue,
    required,
    useNotify,
} from 'react-admin';
import { Alert, Box, Button, Card, CardContent, Typography } from '@mui/material';
import { useFormState } from 'react-hook-form';
import NotificationsIcon from '@mui/icons-material/Notifications';
import SendIcon from '@mui/icons-material/Send';
import { PageContainer, PageHeader } from '../layout/Page';
import { apiUrl, httpClient } from '../dataProvider';

const url = `${apiUrl}/notifications`;

const TestButton = ({ type }: { type: 'telegram' | 'email' }) => {
    const notify = useNotify();
    const { isDirty } = useFormState();
    const [loading, setLoading] = useState(false);
    const send = () => {
        setLoading(true);
        httpClient(`${url}/${type}/test`, { method: 'POST' })
            .then(() => notify('Test notification sent', { type: 'success' }))
            .catch(error => notify(error.message, { type: 'error' }))
            .finally(() => setLoading(false));
    };
    return (
        <Button
            variant="outlined"
            startIcon={<SendIcon />}
            onClick={send}
            disabled={loading || isDirty}
            sx={{ mt: 1 }}
        >
            {isDirty ? 'Save to send a test' : 'Send test'}
        </Button>
    );
};

const secretHelp = (saved: boolean, help: string) =>
    saved ? 'Saved. Leave empty to keep it.' : help;

const TelegramFields = ({ saved }: { saved: boolean }) => (
    <>
        <PasswordInput
            source="telegram.bot_token"
            label="Bot token"
            autoComplete="new-password"
            validate={saved ? undefined : required()}
            helperText={secretHelp(saved, 'Create a bot with @BotFather to get its token.')}
            fullWidth
        />
        <TextInput
            source="telegram.chat_id"
            label="Chat ID"
            validate={required()}
            helperText="Number of the user or group, or @name of a public channel. The bot must be able to write there: send it a message first or add it to the group."
            fullWidth
        />
        <TestButton type="telegram" />
    </>
);

const EmailFields = ({ saved }: { saved: boolean }) => (
    <>
        <TextInput source="email.host" label="SMTP host" validate={required()} fullWidth />
        <NumberInput
            source="email.port"
            label="SMTP port"
            validate={[required(), minValue(1), maxValue(65535)]}
            helperText="Usually 587, or 465 for TLS"
            fullWidth
        />
        <TextInput
            source="email.username"
            label="Username"
            autoComplete="off"
            helperText="Leave empty if the server needs no login"
            fullWidth
        />
        <PasswordInput
            source="email.password"
            label="Password"
            autoComplete="new-password"
            helperText={secretHelp(saved, 'Password of the SMTP server')}
            fullWidth
        />
        <TextInput
            source="email.from"
            label="From"
            validate={required()}
            helperText="Sender address"
            fullWidth
        />
        <TextInput
            source="email.to"
            label="Default recipient"
            validate={email()}
            helperText="Receives the notifications of jobs without their own recipients, and the test"
            fullWidth
        />
        <TestButton type="email" />
    </>
);

const TypeCard = ({ children }: { children: React.ReactNode }) => (
    <Card sx={{ width: '100%', mb: 3 }}>
        <CardContent>{children}</CardContent>
    </Card>
);

const NotificationsForm = () => {
    const notify = useNotify();
    const [settings, setSettings] = useState<any>();
    const [error, setError] = useState<string>();
    const [savedAt, setSavedAt] = useState(0);

    useEffect(() => {
        httpClient(url).then(({ json }) => setSettings(json), e => setError(e.message));
    }, []);

    const save = (values: any) =>
        httpClient(url, { method: 'PUT', body: JSON.stringify(values) }).then(
            ({ json }) => {
                setSettings(json);
                setSavedAt(Date.now());
                notify('Notification settings saved', { type: 'success' });
            },
            e => notify(e.message, { type: 'error' })
        );

    if (error) return <Alert severity="error">{error}</Alert>;
    if (!settings) return null;
    return (
        <SimpleForm
            key={savedAt} // a new form, or the emptied secrets keep it dirty
            record={settings}
            onSubmit={save}
            toolbar={<Toolbar><SaveButton /></Toolbar>}
            sx={{ p: 0 }}
        >
            <FormDataConsumer>
                {({ formData }) => (
                    <>
                        <TypeCard>
                            <Typography variant="h6">Telegram</Typography>
                            <BooleanInput source="telegram.enabled" label="Notify by Telegram" helperText={false} />
                            {formData.telegram?.enabled && (
                                <TelegramFields saved={settings.telegram.has_bot_token} />
                            )}
                        </TypeCard>
                        <TypeCard>
                            <Typography variant="h6">Email</Typography>
                            <BooleanInput source="email.enabled" label="Notify by email" helperText={false} />
                            {formData.email?.enabled && (
                                <EmailFields saved={settings.email.has_password} />
                            )}
                        </TypeCard>
                    </>
                )}
            </FormDataConsumer>
        </SimpleForm>
    );
};

const Notifications = () => (
    <PageContainer>
        <Title title="Notifications" />
        <PageHeader
            icon={NotificationsIcon}
            title="Notifications"
            description="Set up how jobs notify when they finish. Each job can choose when, how and to whom in its own settings."
        />
        <CanAccess
            resource="notifications"
            action="list"
            accessDenied={<Alert severity="error">Only admins can change the notifications.</Alert>}
        >
            <Box sx={{ maxWidth: 900 }}><NotificationsForm /></Box>
        </CanAccess>
    </PageContainer>
);

// A resource shows up in the menu only for users with access to it
const notifications = { list: Notifications, icon: NotificationsIcon };

export default notifications;
