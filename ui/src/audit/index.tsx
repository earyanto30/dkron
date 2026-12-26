import { Datagrid, DateField, List, TextField } from 'react-admin';
import HistoryIcon from '@mui/icons-material/History';
import { PageContainer, PageHeader } from '../layout/Page';

const AuditList = () => (
    <PageContainer>
        <PageHeader
            icon={HistoryIcon}
            title="Audit log"
            description="Who logged in, and who changed, ran or deleted what. The last 5000 events."
        />
        <List perPage={25} exporter={false}>
            <Datagrid rowClick={false} bulkActionButtons={false}>
                <DateField source="time" showTime sortable={false} />
                <TextField source="username" label="User" sortable={false} />
                <TextField source="action" sortable={false} />
                <TextField source="target" sortable={false} emptyText="-" />
                <TextField source="client" label="Address" sortable={false} />
            </Datagrid>
        </List>
    </PageContainer>
);

const audit = { list: AuditList, icon: HistoryIcon, options: { label: 'Audit log' } };

export default audit;
