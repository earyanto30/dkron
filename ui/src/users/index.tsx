import {
    Create,
    Datagrid,
    Edit,
    List,
    PasswordInput,
    SelectInput,
    SimpleForm,
    TextField,
    TextInput,
    required,
} from 'react-admin';
import PeopleIcon from '@mui/icons-material/People';
import { PageContainer, PageHeader } from '../layout/Page';
import { useAccess } from '../access';

const roles = [
    { id: 'user', name: 'User: only the jobs of their teams, or shared with them' },
    { id: 'admin', name: 'Admin: all jobs, users, teams and the cluster' },
];

const PasswordHelp = () => <>At least {useAccess()?.min_password_length ?? 8} characters</>;

const RoleInput = () => (
    <SelectInput source="role" choices={roles} validate={required()} fullWidth />
);

const UserList = () => (
    <PageContainer>
        <PageHeader
            icon={PeopleIcon}
            title="Users"
            description="Manage who can log in and what they can do."
        />
        {/* The API returns every user at once */}
        <List pagination={false} perPage={1000}>
            <Datagrid rowClick="edit" bulkActionButtons={false}>
                <TextField source="username" sortable={false} />
                <TextField source="role" sortable={false} />
            </Datagrid>
        </List>
    </PageContainer>
);

const UserCreate = () => (
    <PageContainer>
        <Create redirect="list">
            <SimpleForm>
                <TextInput source="username" validate={required()} autoComplete="off" fullWidth />
                <PasswordInput
                    source="password"
                    validate={required()}
                    autoComplete="new-password"
                    helperText={<PasswordHelp />}
                    fullWidth
                />
                <RoleInput />
            </SimpleForm>
        </Create>
    </PageContainer>
);

const UserEdit = () => (
    <PageContainer>
        <Edit mutationMode="pessimistic">
            <SimpleForm>
                <TextInput source="username" readOnly fullWidth />
                <PasswordInput
                    source="password"
                    label="New password"
                    autoComplete="new-password"
                    helperText="Leave empty to keep the current password. Changing it logs the user out."
                    fullWidth
                />
                <RoleInput />
            </SimpleForm>
        </Edit>
    </PageContainer>
);

const users = {
    list: UserList,
    create: UserCreate,
    edit: UserEdit,
    icon: PeopleIcon,
};

export default users;
