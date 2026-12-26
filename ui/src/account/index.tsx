import { useState } from 'react';
import { PasswordInput, SaveButton, SimpleForm, Title, Toolbar, required, useLogout, useNotify } from 'react-admin';
import { Button, Card, CardContent, Typography } from '@mui/material';
import AccountIcon from '@mui/icons-material/ManageAccounts';
import { PageContainer, PageHeader } from '../layout/Page';
import { apiUrl, httpClient } from '../dataProvider';
import { useAccess } from '../access';

const validate = (values: any) =>
    values.new_password && values.new_password !== values.repeat ? { repeat: 'The passwords are different' } : {};

const Account = () => {
    const notify = useNotify();
    const logout = useLogout();
    const access = useAccess();
    const [changes, setChanges] = useState(0);

    const changePassword = ({ current_password, new_password }: any) =>
        httpClient(`${apiUrl}/me/password`, {
            method: 'POST',
            body: JSON.stringify({ current_password, new_password }),
        }).then(
            ({ json }) => {
                localStorage.setItem('token', json.token);
                setChanges(changes + 1);
                notify('Password changed. Other sessions were closed.', { type: 'success' });
            },
            e => notify(e.message, { type: 'error' })
        );

    const logoutAll = () =>
        httpClient(`${apiUrl}/me/logout-all`, { method: 'POST' }).then(
            () => logout(),
            e => notify(e.message, { type: 'error' })
        );

    return (
        <PageContainer>
            <Title title="My account" />
            <PageHeader
                icon={AccountIcon}
                title={localStorage.getItem('username') || 'My account'}
                description="Your password and sessions."
            />
            <Card sx={{ maxWidth: 600, mb: 3 }}>
                {/* A new key empties the form */}
                <SimpleForm
                    key={changes}
                    onSubmit={changePassword}
                    validate={validate}
                    toolbar={<Toolbar><SaveButton label="Change password" /></Toolbar>}
                >
                    <PasswordInput source="current_password" autoComplete="current-password" validate={required()} fullWidth />
                    <PasswordInput
                        source="new_password"
                        autoComplete="new-password"
                        validate={required()}
                        helperText={`At least ${access?.min_password_length ?? 8} characters`}
                        fullWidth
                    />
                    <PasswordInput source="repeat" label="Repeat new password" autoComplete="new-password" validate={required()} fullWidth />
                </SimpleForm>
            </Card>
            <Card sx={{ maxWidth: 600 }}>
                <CardContent>
                    <Typography variant="body2" sx={{ mb: 2 }}>
                        Close your sessions on every device, including this one.
                    </Typography>
                    <Button variant="outlined" color="error" onClick={logoutAll}>Log out everywhere</Button>
                </CardContent>
            </Card>
        </PageContainer>
    );
};

export default Account;
