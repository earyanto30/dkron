import { ReactNode, useEffect, useState } from 'react';
import {
    CanAccess,
    NumberInput,
    SaveButton,
    SimpleForm,
    TextArrayInput,
    Title,
    Toolbar,
    maxValue,
    minValue,
    required,
    useNotify,
} from 'react-admin';
import { Alert, Box, Card, CardContent, Chip, Typography } from '@mui/material';
import SecurityIcon from '@mui/icons-material/Security';
import { PageContainer, PageHeader } from '../layout/Page';
import { executorChoices } from '../access';
import { apiUrl, httpClient } from '../dataProvider';

const url = `${apiUrl}/security`;

const LimitInput = ({ min, max, ...props }: { source: string; label: string; helperText: string; min: number; max: number }) => (
    <NumberInput {...props} min={min} max={max} step={1} validate={[required(), minValue(min), maxValue(max)]} fullWidth />
);

const Section = ({ title, children }: { title: string; children: ReactNode }) => (
    <Card sx={{ width: '100%', mb: 3 }}>
        <CardContent>
            <Typography variant="h6" sx={{ mb: 2 }}>{title}</Typography>
            {children}
        </CardContent>
    </Card>
);

const Status = ({ label, on, optional, children }: { label: string; on: boolean; optional?: boolean; children: ReactNode }) => (
    <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, py: 1 }}>
        <Chip size="small" color={on ? 'success' : optional ? 'default' : 'warning'} label={on ? 'On' : 'Off'} sx={{ width: 48 }} />
        <Box>
            <Typography variant="subtitle2">{label}</Typography>
            <Typography variant="body2" color="text.secondary">{children}</Typography>
        </Box>
    </Box>
);

const SecurityForm = () => {
    const notify = useNotify();
    const [settings, setSettings] = useState<any>();
    const [error, setError] = useState<string>();

    useEffect(() => {
        httpClient(url).then(({ json }) => setSettings(json), e => setError(e.message));
    }, []);

    const save = (values: any) =>
        httpClient(url, {
            method: 'PUT',
            body: JSON.stringify({ ...values, admin_executors: values.admin_executors ?? [] }),
        }).then(
            ({ json }) => {
                setSettings(json);
                notify('Security settings saved', { type: 'success' });
            },
            e => notify(e.message, { type: 'error' })
        );

    if (error) return <Alert severity="error">{error}</Alert>;
    if (!settings) return null;
    const { node } = settings;
    return (
        <Box sx={{ maxWidth: 900 }}>
            <SimpleForm
                record={{ id: 'settings', ...settings }}
                onSubmit={save}
                toolbar={<Toolbar sx={{ mb: 3 }}><SaveButton /></Toolbar>}
                sx={{ p: 0 }}
            >
                <Section title="Login">
                    <LimitInput source="session_hours" label="Session length (hours)" helperText="Users log in again after this time. Applies to new logins." min={1} max={720} />
                    <LimitInput source="max_login_failures" label="Wrong passwords allowed" helperText="After these, the address can't log in as that user for a while." min={3} max={100} />
                    <LimitInput source="login_block_minutes" label="Block time (minutes)" helperText="How long the address is blocked." min={1} max={1440} />
                    <LimitInput source="min_password_length" label="Minimum password length" helperText="Applies to new passwords, the current ones keep working." min={8} max={72} />
                </Section>
                <Section title="Jobs">
                    <TextArrayInput
                        source="admin_executors"
                        label="Executors only for admins"
                        options={executorChoices}
                        helperText="Only admins can create or edit jobs that use them. Others can still run these jobs if they have access."
                        fullWidth
                    />
                    <Alert severity="warning" sx={{ mt: 1 }}>
                        The shell, docker and python executors can take control of the nodes, and kubernetes runs
                        anything the cluster allows. If you remove them, anyone who manages jobs in a team can do it.
                    </Alert>
                </Section>
            </SimpleForm>
            <Section title={`Connections between nodes (${node.name})`}>
                <Status label="Shared key" on={node.encrypt}>
                    Nodes need it to join the cluster. Set it with the encrypt option.
                </Status>
                <Status label="Certificates" on={node.tls}>
                    {node.tls_expires
                        ? `Nodes only accept each other with a certificate. This one expires on ${new Date(node.tls_expires).toLocaleDateString()}.`
                        : 'Nodes only accept each other with a certificate. Set them with the tls options.'}
                </Status>
                <Status label="Trusted proxies" optional on={node.trusted_proxies.length > 0}>
                    {node.trusted_proxies.join(', ') || 'Only needed behind a reverse proxy, to know the address of the users.'}
                </Status>
                <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>
                    These are read only. Nodes need them to start and to reach each other, so they are set
                    in the configuration of each node.
                </Typography>
            </Section>
        </Box>
    );
};

const Security = () => (
    <PageContainer>
        <Title title="Security" />
        <PageHeader
            icon={SecurityIcon}
            title="Security"
            description="Login rules and limits of the whole cluster."
        />
        <CanAccess
            resource="security"
            action="list"
            accessDenied={<Alert severity="error">Only admins can change the security settings.</Alert>}
        >
            <SecurityForm />
        </CanAccess>
    </PageContainer>
);

const security = { list: Security, icon: SecurityIcon, options: { label: 'Security' } };

export default security;
