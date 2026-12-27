import {
    Create,
    Datagrid,
    DeleteButton,
    Edit,
    FormDataConsumer,
    FunctionField,
    List,
    PasswordInput,
    SaveButton,
    SelectInput,
    SimpleForm,
    TextField,
    TextInput,
    Toolbar,
    required,
} from 'react-admin';
import KeyIcon from '@mui/icons-material/VpnKey';
import { Alert } from '@mui/material';
import { PageContainer, PageHeader } from '../layout/Page';
import { useFormContext } from 'react-hook-form';
import { UploadButton } from '../files';
import { managedTeams, useAccess } from '../access';

const types = [
    { id: 'secret_text', name: 'Secret text: a token, key or password' },
    { id: 'username_password', name: 'Username and password' },
    { id: 'env_file', name: 'Env file: the variables of a .env file' },
];

const CredentialList = () => (
    <PageContainer>
        <PageHeader
            icon={KeyIcon}
            title="Credentials"
            description="Save secrets once, and use them in jobs by their name."
        />
        {/* The API returns every credential at once */}
        <List pagination={false} perPage={1000} exporter={false}>
            <Datagrid rowClick="edit" bulkActionButtons={false}>
                <TextField source="name" sortable={false} />
                <FunctionField
                    label="Type"
                    render={(record: any) => types.find(({ id }) => id === record.type)?.name.split(':')[0]}
                />
                <TextField source="username" sortable={false} emptyText="-" />
                <FunctionField label="Team" render={(record: any) => record.team || 'Only admins'} />
                <TextField source="description" sortable={false} emptyText="-" />
            </Datagrid>
        </List>
    </PageContainer>
);

const TeamInput = () => {
    const access = useAccess();
    if (!access) return null;
    const admin = access.me.role === 'admin';
    return (
        <SelectInput
            source="team"
            choices={(admin ? access.teams : managedTeams(access.me)).map(name => ({ id: name, name }))}
            emptyText={admin ? 'Only admins' : undefined}
            validate={admin ? undefined : required()}
            parse={(value: string) => value ?? ''}
            helperText={`Members who can manage the jobs of this team can use and change the credential${admin ? '. Leave empty for only admins' : ''}`}
            fullWidth
        />
    );
};

const EnvUpload = () => {
    const { setValue } = useFormContext();
    return (
        // Browsers don't see an extension in .env, so accepting only some would hide it
        <UploadButton accept="" maxKB={64} onText={text => setValue('secret', text, { shouldDirty: true, shouldValidate: true })}>
            Upload .env file
        </UploadButton>
    );
};

const CredentialFields = ({ creating = false }) => (
    <>
        <TextInput
            source="name"
            validate={creating ? required() : undefined}
            readOnly={!creating}
            autoComplete="off"
            helperText={creating ? 'Lowercase letters, numbers, - and _. It can\'t be changed later' : false}
            fullWidth
        />
        <SelectInput source="type" choices={types} defaultValue="secret_text" validate={required()} helperText={false} fullWidth />
        <FormDataConsumer>
            {({ formData }) => {
                const secretProps = {
                    source: 'secret',
                    label: { username_password: 'Password', env_file: 'Contents of the .env file' }[formData.type as string] ?? 'Secret',
                    validate: creating ? required() : undefined,
                    helperText: creating
                        ? 'At least 4 characters. It is encrypted, and nobody can see it after saving'
                        : 'Leave empty to keep the current one',
                    fullWidth: true,
                };
                return formData.type === 'username_password' ? (
                    <>
                        <TextInput source="username" validate={required()} autoComplete="off" helperText={false} fullWidth />
                        <PasswordInput {...secretProps} autoComplete="new-password" />
                    </>
                ) : (
                    <>
                        {/* A password field would lose the lines of private keys */}
                        <TextInput
                            {...secretProps}
                            multiline
                            maxRows={8}
                            autoComplete="off"
                            inputProps={{ spellCheck: false, style: { WebkitTextSecurity: 'disc' } as any }}
                        />
                        {formData.type === 'env_file' && <EnvUpload />}
                    </>
                );
            }}
        </FormDataConsumer>
        <TeamInput />
        <TextInput source="description" helperText={false} fullWidth />
    </>
);

const Usage = () => (
    <FormDataConsumer>
        {({ formData }) => (formData.type === 'env_file' ? (
            <Alert severity="info" sx={{ width: '100%', boxSizing: 'border-box', mb: 2 }}>
                Set <code>env_file</code> to <code>{`{{credential:${formData.name || 'name'}}}`}</code> in a python, shell, docker or
                kubernetes job. It gets each variable of the file, like <code>os.environ["DB_PASSWORD"]</code> in Python.
            </Alert>
        ) : (
            <Alert severity="info" sx={{ width: '100%', boxSizing: 'border-box', mb: 2 }}>
                Use <code>{`{{credential:${formData.name || 'name'}}}`}</code> in the executor configuration of a job
                {formData.type === 'username_password' && (
                    <>, and <code>{`{{credential:${formData.name || 'name'}:username}}`}</code> for the username</>
                )}. For commands, put it in <code>env</code> as <code>{`PASSWORD={{credential:${formData.name || 'name'}}}`}</code> and
                use <code>"$PASSWORD"</code>.
            </Alert>
        ))}
    </FormDataConsumer>
);

const CredentialCreate = () => (
    <PageContainer>
        <Create redirect="list">
            <SimpleForm>
                <Usage />
                <CredentialFields creating />
            </SimpleForm>
        </Create>
    </PageContainer>
);

const CredentialEdit = () => (
    <PageContainer>
        <Edit mutationMode="pessimistic">
            <SimpleForm
                toolbar={
                    <Toolbar sx={{ justifyContent: 'space-between' }}>
                        <SaveButton />
                        <DeleteButton mutationMode="pessimistic" />
                    </Toolbar>
                }
            >
                <Usage />
                <CredentialFields />
            </SimpleForm>
        </Edit>
    </PageContainer>
);

const credentials = { list: CredentialList, create: CredentialCreate, edit: CredentialEdit, icon: KeyIcon };

export default credentials;
